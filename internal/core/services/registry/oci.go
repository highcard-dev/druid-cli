package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	"github.com/highcard-dev/druid-cli/internal/utils"
	"github.com/highcard-dev/druid-cli/internal/utils/logger"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"go.uber.org/zap"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/file"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/errcode"
	"oras.land/oras-go/v2/registry/remote/retry"
)

const annotationDruidFileMode = "gg.druid.file.mode"
const chmodModeMask = os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky

type OciClient struct {
	credentialStore *CredentialStore
	sessionHost     string
	mountedToken    func() (string, error)
	sessionToken    func(context.Context, string) (string, error)
	// httpClient optionally overrides the HTTP client used by GetRepo.
	// When nil, the default retry client or auth client is used.
	httpClient *http.Client
	// plainHTTP forces plain HTTP (no TLS) for registry communication.
	plainHTTP bool
	// disableTarReproducible opts out of reproducible tar layers for pushes.
	disableTarReproducible bool
}

func NewOciClient(credentialStore *CredentialStore) *OciClient {
	return &OciClient{
		credentialStore: credentialStore,
		plainHTTP:       plainHTTPFromEnv(),
	}
}

// UseSessionTokens resolves short-lived credentials for one registry only.
func (c *OciClient) UseSessionTokens(host string, token func(context.Context, string) (string, error)) {
	c.sessionHost, c.sessionToken = host, token
}

// UseMountedToken restricts this client to the job's registry and reloads the grant for each request.
func (c *OciClient) UseMountedToken(host string, read func() (string, error)) {
	c.sessionHost, c.mountedToken = host, read
}

type mountedGrantTransport struct {
	host      string
	plainHTTP bool
	read      func() (string, error)
	next      http.RoundTripper
}

func (t mountedGrantTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Signed redirects to object storage must not carry the registry grant.
	if req.URL.Host == t.host && (req.URL.Scheme == "https" || t.plainHTTP && req.URL.Scheme == "http") {
		token, err := t.read()
		if err != nil {
			if req.Body != nil {
				_ = req.Body.Close()
			}
			return nil, err
		}
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return t.next.RoundTrip(req)
}

func plainHTTPFromEnv() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("DRUID_REGISTRY_PLAIN_HTTP")))
	return value == "1" || value == "true" || value == "yes"
}

// DisableTarReproducible preserves source file timestamps in pushed tar layers.
func (c *OciClient) DisableTarReproducible() {
	c.disableTarReproducible = true
}

func (c *OciClient) newFileStore(root string) (*file.Store, error) {
	fs, err := file.New(root)
	if err != nil {
		return nil, err
	}
	fs.TarReproducible = !c.disableTarReproducible
	return fs, nil
}

func (c *OciClient) GetRepo(repoUrl string) (*remote.Repository, error) {
	repo, err := remote.NewRepository(repoUrl)
	if err != nil {
		return nil, err
	}

	repo.PlainHTTP = c.plainHTTP

	httpClient := retry.DefaultClient
	if c.httpClient != nil {
		httpClient = c.httpClient
	}

	managed := repo.Reference.Registry == c.sessionHost
	if c.mountedToken != nil && !managed {
		return nil, fmt.Errorf("job registry grant is restricted to %s", c.sessionHost)
	}
	if managed && repo.PlainHTTP && repo.Reference.Registry != "localhost" && !strings.HasPrefix(repo.Reference.Registry, "localhost:") && !strings.HasPrefix(repo.Reference.Registry, "127.0.0.1:") {
		return nil, fmt.Errorf("Druid registry credentials require HTTPS")
	}
	if c.mountedToken != nil {
		scoped := *httpClient
		next := scoped.Transport
		if next == nil {
			next = http.DefaultTransport
		}
		scoped.Transport = mountedGrantTransport{host: c.sessionHost, plainHTTP: c.plainHTTP, read: c.mountedToken, next: next}
		repo.Client = &scoped
		return repo, nil
	}
	cred, _ := c.credentialStore.CredentialForRepo(repoUrl)
	if managed && c.sessionToken != nil && cred.Username == "" {
		repo.Client = &auth.Client{Client: httpClient, Cache: auth.NewCache(), Credential: func(ctx context.Context, host string) (auth.Credential, error) {
			if host != c.sessionHost {
				return auth.EmptyCredential, nil
			}
			token, err := c.sessionToken(ctx, repo.Reference.Repository)
			return auth.Credential{AccessToken: token}, err
		}}
		return repo, nil
	}
	if cred.Username == "" || cred.Password == "" {
		logger.Log().Warn("No registry credentials found for " + repoUrl + ". Trying to pull anonymously")
		if c.httpClient != nil {
			repo.Client = &auth.Client{
				Client: httpClient,
				Cache:  auth.DefaultCache,
			}
		}
	} else {
		host := extractHost(repoUrl)
		repo.Client = &auth.Client{
			Client:     httpClient,
			Cache:      auth.NewCache(),
			Credential: auth.StaticCredential(host, cred),
		}
	}

	return repo, nil
}

// checkPushAccess triggers the OCI auth challenge-response flow against
// the repository so that credential / network problems surface before
// any expensive local packing work.
func (c *OciClient) checkPushAccess(ctx context.Context, repo *remote.Repository) error {
	err := repo.Tags(ctx, "", func(tags []string) error { return nil })
	if err == nil || isRepoNotFound(err) {
		return nil
	}
	return fmt.Errorf("registry auth check failed: %w", err)
}

func isRepoNotFound(err error) bool {
	var errResp *errcode.ErrorResponse
	if errors.As(err, &errResp) && errResp.StatusCode == http.StatusNotFound {
		return true
	}
	return errors.Is(err, errdef.ErrNotFound)
}

func extractHost(repoUrl string) string {
	repoUrl = strings.TrimPrefix(repoUrl, "https://")
	repoUrl = strings.TrimPrefix(repoUrl, "http://")
	if idx := strings.Index(repoUrl, "/"); idx > 0 {
		return repoUrl[:idx]
	}
	return repoUrl
}

func ValidateCredentials(host, username, password string) error {
	registryHost := extractHost(host)

	reg, err := remote.NewRegistry(registryHost)
	if err != nil {
		return fmt.Errorf("invalid registry host: %w", err)
	}

	reg.PlainHTTP = plainHTTPFromEnv()
	reg.Client = &auth.Client{
		Client: retry.DefaultClient,
		Cache:  auth.NewCache(),
		Credential: auth.StaticCredential(registryHost, auth.Credential{
			Username: username,
			Password: password,
		}),
	}

	if err := reg.Ping(context.Background()); err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}

	return nil
}

func (c *OciClient) Pull(dir string, artifact string) error {
	return c.PullSelective(dir, artifact, true, nil)
}

func (c *OciClient) PullSelective(dir string, artifact string, includeData bool, progress *domain.SnapshotProgress) error {
	return c.PullSelectiveWithOptions(dir, artifact, includeData, progress, TransferOptions{})
}

func (c *OciClient) PullSelectiveWithOptions(dir string, artifact string, includeData bool, progress *domain.SnapshotProgress, options TransferOptions) error {

	repo, ref, _ := utils.ParseArtifactRef(artifact)
	if repo == "" || ref == "" {
		return fmt.Errorf("reference (tag or digest) must be set")
	}

	logger.Log().Info("Starting pull from registry",
		zap.String("repo", repo),
		zap.String("ref", ref),
		zap.Bool("includeData", includeData),
	)

	ctx := context.Background()

	repoInstance, err := c.GetRepo(repo)
	if err != nil {
		return err
	}

	err = os.MkdirAll(dir, 0755)
	if err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	fs, err := file.New(filepath.Join(dir))
	if err != nil {
		return err
	}

	defer fs.Close()

	var completed atomic.Int64
	var totalLayers atomic.Int64
	var totalPullBytes atomic.Int64
	var bytesDownloaded atomic.Int64

	if progress != nil {
		progress.Mode.Store(domain.SnapshotProgressModeRestore)
		progress.Percentage.Store(0)
	}

	copyOpts := oras.CopyOptions{
		CopyGraphOptions: oras.CopyGraphOptions{
			FindSuccessors: func(ctx context.Context, fetcher content.Fetcher, desc v1.Descriptor) ([]v1.Descriptor, error) {
				successors, err := content.Successors(ctx, fetcher, desc)
				if err != nil {
					return nil, err
				}

				if !includeData {
					filtered := make([]v1.Descriptor, 0, len(successors))
					for _, s := range successors {
						baseType := strings.TrimSuffix(s.MediaType, "+gzip")
						if baseType == string(domain.ArtifactTypeScrollData) {
							path := s.Annotations["org.opencontainers.image.path"]
							logger.Log().Debug("Skipping data layer", zap.String("digest", s.Digest.String()), zap.String("path", path))
							continue
						}
						filtered = append(filtered, s)
					}
					if len(filtered) > 0 {
						totalLayers.Store(int64(len(filtered)))
						var size int64
						for _, s := range filtered {
							size += s.Size
						}
						totalPullBytes.Store(size)
					}
					return filtered, nil
				}

				if len(successors) > 0 {
					totalLayers.Store(int64(len(successors)))
					var size int64
					for _, s := range successors {
						size += s.Size
					}
					totalPullBytes.Store(size)
				}
				return successors, nil
			},
			PreCopy: func(ctx context.Context, desc v1.Descriptor) error {
				title := desc.Annotations["org.opencontainers.image.title"]
				compressed := strings.HasSuffix(desc.MediaType, "+gzip")
				logger.Log().Debug("Downloading layer",
					zap.String("title", title),
					zap.String("mediaType", desc.MediaType),
					zap.Int64("size", desc.Size),
					zap.Bool("compressed", compressed),
					zap.String("digest", desc.Digest.String()),
				)
				return nil
			},
			PostCopy: func(ctx context.Context, desc v1.Descriptor) error {
				done := completed.Add(1)
				total := totalLayers.Load()
				bytesDownloaded.Add(desc.Size)
				if progress != nil && total > 0 {
					pct := done * 100 / total
					progress.Percentage.Store(pct)
				}
				title := desc.Annotations["org.opencontainers.image.title"]
				logger.Log().Debug("Pulled layer",
					zap.String("title", title),
					zap.Int64("size", desc.Size),
					zap.String("digest", desc.Digest.String()),
					zap.String("progress", fmt.Sprintf("%d/%d", done, total)),
				)
				if err := applyDescriptorMode(dir, desc); err != nil {
					return err
				}
				return nil
			},
			OnCopySkipped: func(ctx context.Context, desc v1.Descriptor) error {
				done := completed.Add(1)
				total := totalLayers.Load()
				bytesDownloaded.Add(desc.Size)
				if progress != nil && total > 0 {
					pct := done * 100 / total
					progress.Percentage.Store(pct)
				}
				title := desc.Annotations["org.opencontainers.image.title"]
				logger.Log().Debug("Layer already exists locally, skipped",
					zap.String("title", title),
					zap.Int64("size", desc.Size),
					zap.String("digest", desc.Digest.String()),
					zap.String("progress", fmt.Sprintf("%d/%d", done, total)),
				)
				return nil
			},
		},
	}

	stopProgress := utils.StartTransferProgressTicker("Download", &bytesDownloaded, &totalPullBytes, &completed, &totalLayers)

	// Use a constant destination reference for the local file store so digest references
	// (which contain ':' and other characters) don't become a tag key.
	const dstRef = "root"
	manifestDescriptor, err := oras.Copy(ctx, repoInstance, ref, fs, dstRef, copyOpts)
	stopProgress()
	if err != nil {
		if progress != nil {
			progress.Mode.Store(domain.SnapshotProgressModeIdle)
		}
		return err
	}

	if progress != nil {
		progress.Percentage.Store(100)
		progress.Mode.Store(domain.SnapshotProgressModeIdle)
	}

	logger.Log().Info("Manifest pulled", zap.String("digest", manifestDescriptor.Digest.String()), zap.String("mediaType", manifestDescriptor.MediaType))

	jsonData, err := json.Marshal(&manifestDescriptor)
	if err != nil {
		return fmt.Errorf("failed to marshal manifest descriptor: %w", err)
	}

	bs, err := content.FetchAll(ctx, repoInstance, manifestDescriptor)
	if err != nil {
		return fmt.Errorf("failed to fetch manifest descriptor: %w", err)
	}

	fullDesc := v1.Descriptor{}
	err = json.Unmarshal(bs, &fullDesc)
	if err != nil {
		return fmt.Errorf("failed to unmarshal manifest descriptor: %w", err)
	}

	annotations := fullDesc.Annotations
	fileName := filepath.Join(dir, "manifest.json")
	if options.PreserveReleaseManifest {
		preserved, readErr := os.ReadFile(fileName)
		if readErr != nil {
			return fmt.Errorf("preserve-release-manifest requires manifest.json in artifact: %w", readErr)
		}
		var descriptor v1.Descriptor
		if err := json.Unmarshal(preserved, &descriptor); err != nil || descriptor.Digest.String() == "" {
			if err == nil {
				err = fmt.Errorf("descriptor digest is empty")
			}
			return fmt.Errorf("preserve-release-manifest requires a valid manifest.json in artifact: %w", err)
		}
	} else if err = os.WriteFile(fileName, jsonData, 0644); err != nil {
		return fmt.Errorf("failed to write manifest descriptor: %w", err)
	}

	annotationsJson, err := json.Marshal(annotations)
	if err != nil {
		return fmt.Errorf("failed to marshal annotations: %w", err)
	}
	fileName = filepath.Join(dir, "annotations.json")
	err = os.WriteFile(fileName, annotationsJson, 0644)
	if err != nil {
		return fmt.Errorf("failed to write annotations: %w", err)
	}

	return nil
}

func (c *OciClient) FetchFile(artifact string, filePath string) ([]byte, error) {
	repo, ref, _ := utils.ParseArtifactRef(artifact)
	if repo == "" || ref == "" {
		return nil, fmt.Errorf("reference (tag or digest) must be set")
	}
	filePath = cleanOCIFilePath(filePath)
	if filePath == "" {
		return nil, fmt.Errorf("file path is required")
	}

	ctx := context.Background()
	repoInstance, err := c.GetRepo(repo)
	if err != nil {
		return nil, err
	}
	rootDesc, err := oras.Resolve(ctx, repoInstance, ref, oras.DefaultResolveOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve %s: %w", ref, err)
	}
	data, err := fetchFileFromOCI(ctx, repoInstance, rootDesc, filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch %s from %s: %w", filePath, artifact, err)
	}
	return data, nil
}

func (c *OciClient) ResolveDigest(artifact string) (string, error) {
	repo, ref, _ := utils.ParseArtifactRef(artifact)
	if repo == "" || ref == "" {
		return "", fmt.Errorf("reference (tag or digest) must be set")
	}
	repoInstance, err := c.GetRepo(repo)
	if err != nil {
		return "", err
	}
	desc, err := oras.Resolve(context.Background(), repoInstance, ref, oras.DefaultResolveOptions)
	if err != nil {
		return "", fmt.Errorf("failed to resolve %s: %w", ref, err)
	}
	return desc.Digest.String(), nil
}

func (c *OciClient) ResolveAnnotationInfo(artifact string) (domain.AnnotationInfo, error) {
	repo, ref, _ := utils.ParseArtifactRef(artifact)
	if repo == "" || ref == "" {
		return domain.AnnotationInfo{}, fmt.Errorf("reference (tag or digest) must be set")
	}
	repoInstance, err := c.GetRepo(repo)
	if err != nil {
		return domain.AnnotationInfo{}, err
	}
	desc, err := oras.Resolve(context.Background(), repoInstance, ref, oras.DefaultResolveOptions)
	if err != nil {
		return domain.AnnotationInfo{}, fmt.Errorf("failed to resolve %s: %w", ref, err)
	}
	manifest, err := content.FetchAll(context.Background(), repoInstance, desc)
	if err != nil {
		return domain.AnnotationInfo{}, fmt.Errorf("failed to fetch manifest for %s: %w", ref, err)
	}
	var fullDesc v1.Descriptor
	if err := json.Unmarshal(manifest, &fullDesc); err != nil {
		return domain.AnnotationInfo{}, fmt.Errorf("failed to parse manifest for %s: %w", ref, err)
	}
	annotations := fullDesc.Annotations
	return domain.AnnotationInfo{
		MinRam:  annotations["gg.druid.scroll.minRam"],
		MinDisk: annotations["gg.druid.scroll.minDisk"],
		MinCpu:  annotations["gg.druid.scroll.minCpu"],
		Image:   annotations["gg.druid.scroll.image"],
		Smart:   annotations["gg.druid.scroll.smart"] == "true",
	}, nil
}

func fetchFileFromOCI(ctx context.Context, fetcher content.Fetcher, rootDesc v1.Descriptor, filePath string) ([]byte, error) {
	seen := map[string]bool{}
	queue := []v1.Descriptor{rootDesc}
	if rootDesc.Digest.String() != "" {
		seen[rootDesc.Digest.String()] = true
	}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if !descriptorCanHaveChildren(current) {
			continue
		}
		successors, err := content.Successors(ctx, fetcher, current)
		if err != nil {
			return nil, err
		}
		for _, desc := range successors {
			if descriptorMatchesPath(desc, filePath) {
				return content.FetchAll(ctx, fetcher, desc)
			}
			key := desc.Digest.String()
			if key == "" || seen[key] || !descriptorCanHaveChildren(desc) {
				continue
			}
			seen[key] = true
			queue = append(queue, desc)
		}
	}
	return nil, fmt.Errorf("%s not found in artifact", filePath)
}

func descriptorMatchesPath(desc v1.Descriptor, want string) bool {
	for _, key := range []string{"org.opencontainers.image.path", "org.opencontainers.image.title"} {
		if cleanOCIFilePath(desc.Annotations[key]) == want {
			return true
		}
	}
	return false
}

func descriptorCanHaveChildren(desc v1.Descriptor) bool {
	mediaType := strings.TrimSuffix(desc.MediaType, "+gzip")
	return mediaType == v1.MediaTypeImageManifest ||
		mediaType == v1.MediaTypeImageIndex ||
		strings.Contains(mediaType, "manifest") ||
		strings.Contains(mediaType, "index")
}

func cleanOCIFilePath(filePath string) string {
	filePath = filepath.ToSlash(strings.TrimSpace(filePath))
	filePath = strings.TrimLeft(filePath, "/")
	filePath = strings.TrimPrefix(filePath, "./")
	filePath = path.Clean(filePath)
	if filePath == "." {
		return ""
	}
	return filePath
}

func (c *OciClient) CanUpdateTag(current v1.Descriptor, r string, tag string) (bool, error) {
	repo, err := c.GetRepo(r)
	if err != nil {
		return false, err
	}

	disc, err := oras.Resolve(context.Background(), repo, tag, oras.DefaultResolveOptions)
	if err != nil {
		return false, err
	}

	if current.Digest.String() != disc.Digest.String() {
		return true, nil
	}

	return false, nil
}

func (c *OciClient) packFolders(fs *file.Store, folder string, dirs []string, artifactType domain.ArtifactType, path string) ([]v1.Descriptor, error) {
	ctx := context.Background()

	fileDescriptors := make([]v1.Descriptor, 0, len(dirs))
	for _, name := range dirs {
		fullPath := filepath.Join(path, name)
		logger.Log().Info("Packing layer",
			zap.String("path", fullPath),
			zap.String("artifactType", string(artifactType)),
		)

		fileDescriptor, err := fs.Add(ctx, fullPath, string(artifactType), fullPath)
		if err != nil {
			return []v1.Descriptor{}, err
		}
		annotateDescriptorMode(folder, fullPath, &fileDescriptor)
		fileDescriptors = append(fileDescriptors, fileDescriptor)
		logger.Log().Info("Packed layer",
			zap.String("path", fullPath),
			zap.String("digest", fileDescriptor.Digest.String()),
		)
	}

	return fileDescriptors, nil
}

func annotateDescriptorMode(folder string, layerPath string, desc *v1.Descriptor) {
	info, err := os.Stat(filepath.Join(folder, filepath.FromSlash(layerPath)))
	if err != nil {
		return
	}
	if desc.Annotations == nil {
		desc.Annotations = map[string]string{}
	}
	desc.Annotations[annotationDruidFileMode] = strconv.FormatUint(uint64(info.Mode()&chmodModeMask), 8)
}

func applyDescriptorMode(root string, desc v1.Descriptor) error {
	modeValue := desc.Annotations[annotationDruidFileMode]
	if modeValue == "" {
		return nil
	}

	path := desc.Annotations["org.opencontainers.image.path"]
	if path == "" {
		path = desc.Annotations["org.opencontainers.image.title"]
	}
	if path == "" {
		return nil
	}

	mode, err := strconv.ParseUint(modeValue, 8, 32)
	if err != nil {
		return fmt.Errorf("invalid descriptor file mode %q for %s: %w", modeValue, path, err)
	}
	if err := os.Chmod(filepath.Join(root, filepath.FromSlash(path)), os.FileMode(mode)); err != nil {
		return fmt.Errorf("failed to chmod %s to %s: %w", path, modeValue, err)
	}
	return nil
}

// DefaultCategoryMarkdownPattern matches locale markdown basenames such as de-DE.md (used by PushCategory).
const DefaultCategoryMarkdownPattern = `^[a-z]{2}-[A-Z]{2}\.md$`

// createMetaDescriptors packs children of folder/fsPath as meta layers. If namePattern is non-empty,
// it must be a valid regexp; only non-empty regular files whose basename matches are included (directories are skipped).
// If namePattern is empty, every immediate child is passed to packFolders (directories may become archives).
func (c *OciClient) createMetaDescriptors(fs *file.Store, folder string, fsPath string, namePattern string) ([]v1.Descriptor, error) {
	metaPath := filepath.Join(folder, fsPath)
	exists, _ := utils.FileExists(metaPath)
	if !exists {
		return nil, fmt.Errorf("meta file %s not found", metaPath)
	}

	entries, err := os.ReadDir(metaPath)
	if err != nil {
		return nil, fmt.Errorf("read meta directory: %w", err)
	}

	var fileRE *regexp.Regexp
	if namePattern != "" {
		fileRE, err = regexp.Compile(namePattern)
		if err != nil {
			return nil, fmt.Errorf("invalid name pattern: %w", err)
		}
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if fileRE != nil {
			if e.IsDir() || !fileRE.MatchString(e.Name()) {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				return nil, fmt.Errorf("stat %s: %w", filepath.Join(metaPath, e.Name()), err)
			}
			if !fi.Mode().IsRegular() {
				continue
			}
			if fi.Size() == 0 {
				logger.Log().Warn("Skipping empty meta file", zap.String("path", filepath.Join(metaPath, e.Name())))
				continue
			}
		}
		names = append(names, e.Name())
	}

	if fileRE != nil && len(names) == 0 {
		return nil, fmt.Errorf("no files matching pattern %q in %s", namePattern, metaPath)
	}

	return c.packFolders(fs, folder, names, domain.ArtifactTypeScrollMeta, fsPath)
}

// pushBlobWithRetry pushes a single blob from src to dst, retrying up to
// maxRetries times on transient failures. bytesUploaded is updated in
// real-time as data is streamed. Returns (true, nil) when the blob already
// exists in the destination and was skipped.
func pushBlobWithRetry(ctx context.Context, src *file.Store, dst *remote.Repository, desc v1.Descriptor, maxRetries int, bytesUploaded *atomic.Int64) (bool, error) {
	baseline := bytesUploaded.Load()
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			bytesUploaded.Store(baseline)
		}

		exists, err := dst.Exists(ctx, desc)
		if err == nil && exists {
			bytesUploaded.Store(baseline + desc.Size)
			return true, nil
		}

		rc, err := src.Fetch(ctx, desc)
		if err != nil {
			return false, fmt.Errorf("failed to read local blob: %w", err)
		}

		pr := utils.NewCountingReader(rc, bytesUploaded)
		err = dst.Push(ctx, desc, pr)
		rc.Close()
		if err == nil {
			return false, nil
		}

		if errors.Is(err, errdef.ErrAlreadyExists) {
			bytesUploaded.Store(baseline + desc.Size)
			return true, nil
		}

		lastErr = err
		if attempt < maxRetries {
			backoff := time.Duration(attempt+1) * 2 * time.Second
			logger.Log().Warn("Layer push failed, retrying",
				zap.String("title", desc.Annotations["org.opencontainers.image.title"]),
				zap.String("digest", desc.Digest.String()),
				zap.Int("attempt", attempt+1),
				zap.Int("maxRetries", maxRetries),
				zap.Duration("backoff", backoff),
				zap.Error(err),
			)
			time.Sleep(backoff)
		}
	}
	return false, fmt.Errorf("failed after %d attempts: %w", maxRetries+1, lastErr)
}

// copyToRegistry handles progress tracking, per-layer retries, and the
// final manifest push via oras.Copy. It is shared by Push and PushCategory.
func copyToRegistry(ctx context.Context, fs *file.Store, repo *remote.Repository, tag string, layers []v1.Descriptor, maxRetries int) error {
	var totalBytes atomic.Int64
	for _, desc := range layers {
		totalBytes.Add(desc.Size)
	}

	logger.Log().Info("Starting push to registry",
		zap.String("repo", repo.Reference.Repository),
		zap.String("tag", tag),
		zap.Int("layers", len(layers)),
		zap.Int64("totalSize", totalBytes.Load()),
	)

	var completed atomic.Int64
	var bytesUploaded atomic.Int64
	var totalLayers atomic.Int64
	totalLayers.Store(int64(len(layers)))

	stopProgress := utils.StartTransferProgressTicker("Upload", &bytesUploaded, &totalBytes, &completed, &totalLayers)

	for _, desc := range layers {
		title := desc.Annotations["org.opencontainers.image.title"]
		logger.Log().Info("Uploading layer",
			zap.String("title", title),
			zap.String("mediaType", desc.MediaType),
			zap.Int64("size", desc.Size),
			zap.String("digest", desc.Digest.String()),
		)

		skipped, err := pushBlobWithRetry(ctx, fs, repo, desc, maxRetries, &bytesUploaded)
		if err != nil {
			stopProgress()
			return fmt.Errorf("failed to push layer %s: %w", title, err)
		}

		done := completed.Add(1)
		total := totalLayers.Load()

		if skipped {
			logger.Log().Info("Layer already exists, skipped",
				zap.String("title", title),
				zap.Int64("size", desc.Size),
				zap.String("digest", desc.Digest.String()),
				zap.String("progress", fmt.Sprintf("%d/%d", done, total)),
			)
		} else {
			logger.Log().Info("Pushed layer",
				zap.String("title", title),
				zap.Int64("size", desc.Size),
				zap.String("digest", desc.Digest.String()),
				zap.String("progress", fmt.Sprintf("%d/%d", done, total)),
			)
		}
	}

	stopProgress()

	logger.Log().Info("Pushing manifest",
		zap.String("repo", repo.Reference.Repository),
		zap.String("tag", tag),
	)
	_, err := oras.Copy(ctx, fs, tag, repo, tag, oras.CopyOptions{})
	if err != nil {
		return err
	}

	logger.Log().Info("Push complete",
		zap.String("repo", repo.Reference.Repository),
		zap.String("tag", tag),
	)

	return nil
}

func (c *OciClient) Push(folder string, repo string, tag string, overrides map[string]string, packMeta bool, scrollFile *domain.File) (v1.Descriptor, error) {
	return c.PushWithOptions(folder, repo, tag, overrides, packMeta, scrollFile, TransferOptions{})
}

func (c *OciClient) PushWithOptions(folder string, repo string, tag string, overrides map[string]string, packMeta bool, scrollFile *domain.File, options TransferOptions) (v1.Descriptor, error) {
	ctx := context.Background()

	// Authenticate before doing any expensive local work.
	repoInstance, err := c.GetRepo(repo)
	if err != nil {
		return v1.Descriptor{}, err
	}
	if err := c.checkPushAccess(ctx, repoInstance); err != nil {
		return v1.Descriptor{}, err
	}

	// Discover pushable files.
	fsFileNames := []string{}
	for fileName, artifactType := range domain.ScrollFiles {
		if artifactType != domain.ArtifactTypeScrollData && artifactType != domain.ArtifactTypeScrollFs {
			continue
		}
		// Skip the data directory, it is auto-chunked and packed individually further below.
		if fileName == domain.ScrollDataDir {
			continue
		}
		exists, _ := utils.FileExists(filepath.Join(folder, fileName))
		if exists {
			fsFileNames = append(fsFileNames, fileName)
		} else {
			logger.Log().Warn("Path does not exist, skipping", zap.String("path", fileName))
		}
	}
	if len(fsFileNames) == 0 {
		return v1.Descriptor{}, fmt.Errorf("no files found to push")
	}
	if options.PreserveReleaseManifest {
		manifest, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
		if err != nil {
			return v1.Descriptor{}, fmt.Errorf("preserve-release-manifest requires manifest.json: %w", err)
		}
		var descriptor v1.Descriptor
		if err := json.Unmarshal(manifest, &descriptor); err != nil || descriptor.Digest.String() == "" {
			if err == nil {
				err = fmt.Errorf("descriptor digest is empty")
			}
			return v1.Descriptor{}, fmt.Errorf("preserve-release-manifest requires a valid manifest.json: %w", err)
		}
		fsFileNames = append(fsFileNames, "manifest.json")
	}
	// Map iteration order must not change the manifest digest of an identical
	// release. These root paths are disjoint, so sorting preserves extraction.
	sort.Strings(fsFileNames)

	fs, err := c.newFileStore(folder)
	if err != nil {
		return v1.Descriptor{}, err
	}
	defer fs.Close()

	// Pack scroll FS layers.
	descriptorsForRoot, err := c.packFolders(fs, folder, fsFileNames, domain.ArtifactTypeScrollFs, "")
	if err != nil {
		return v1.Descriptor{}, err
	}

	// Pack meta descriptors.
	if packMeta {
		metaDescriptors, err := c.createMetaDescriptors(fs, folder, ".meta", "")
		if err != nil {
			return v1.Descriptor{}, err
		}
		descriptorsForRoot = append(descriptorsForRoot, metaDescriptors...)
	}

	// Pack data directory chunks.
	dataDir := utils.GetDataDirFromScrollDir(folder)
	dataExists, _ := utils.FileExists(dataDir)
	if scrollFile != nil && scrollFile.Volumes != nil && !options.PreserveReleaseManifest {
		volumeNames := make([]string, 0, len(scrollFile.Volumes))
		for name := range scrollFile.Volumes {
			volumeNames = append(volumeNames, name)
		}
		sort.Strings(volumeNames)
		for _, name := range volumeNames {
			if !domain.ValidVolumeName(name) {
				return v1.Descriptor{}, fmt.Errorf("invalid volume name %q", name)
			}
			volume := scrollFile.Volumes[name]
			if len(volume.Chunks) == 0 {
				continue
			}
			volumePath := filepath.Join(domain.ScrollDataDir, name)
			chunks, err := utils.AutoChunkDataDir(filepath.Join(folder, volumePath), volume.Chunks)
			if err != nil {
				return v1.Descriptor{}, fmt.Errorf("pack volume %s: %w", name, err)
			}
			for _, chunk := range chunks {
				layerPath := filepath.Join(volumePath, chunk.Path)
				// Install commands can create declared chunks after the initial push.
				if _, err := os.Lstat(filepath.Join(folder, layerPath)); os.IsNotExist(err) {
					continue
				} else if err != nil {
					return v1.Descriptor{}, err
				}
				desc, err := fs.Add(ctx, layerPath, string(domain.ArtifactTypeScrollData), layerPath)
				if err != nil {
					return v1.Descriptor{}, fmt.Errorf("pack volume %s chunk %s: %w", name, chunk.Name, err)
				}
				annotateDescriptorMode(folder, layerPath, &desc)
				desc.Annotations["gg.druid.scroll.volume"] = name
				descriptorsForRoot = append(descriptorsForRoot, desc)
			}
		}
	} else if dataExists {
		var explicitChunks []*domain.Chunks
		// A backup is a complete runtime snapshot, not the release's curated
		// chunk selection. Include files created since installation as well.
		if scrollFile != nil && !options.PreserveReleaseManifest {
			explicitChunks = scrollFile.Chunks
		}
		chunks, err := utils.AutoChunkDataDir(dataDir, explicitChunks)
		if err != nil {
			return v1.Descriptor{}, fmt.Errorf("failed to auto-chunk data directory: %w", err)
		}
		for _, chunk := range chunks {
			var layerPath string
			if chunk.Path == "." {
				layerPath = "data"
			} else {
				layerPath = filepath.Join("data", chunk.Path)
			}

			chunkFullPath := filepath.Join(dataDir, chunk.Path)
			chunkExists, _ := utils.FileExists(chunkFullPath)
			if !chunkExists {
				logger.Log().Warn("Data chunk does not exist, skipping", zap.String("path", chunk.Path))
				continue
			}
			fileInfo, err := os.Stat(chunkFullPath)
			if err != nil {
				return v1.Descriptor{}, fmt.Errorf("failed to stat data chunk %s: %w", chunk.Name, err)
			}
			if fileInfo.Mode().IsRegular() && fileInfo.Size() == 0 {
				logger.Log().Warn("Data chunk is empty, skipping", zap.String("path", chunk.Path))
				continue
			}

			logger.Log().Info("Packing layer",
				zap.String("path", layerPath),
				zap.String("artifactType", string(domain.ArtifactTypeScrollData)),
			)
			desc, err := fs.Add(ctx, layerPath, string(domain.ArtifactTypeScrollData), layerPath)
			if err != nil {
				return v1.Descriptor{}, fmt.Errorf("failed to pack data chunk %s: %w", chunk.Name, err)
			}
			annotateDescriptorMode(folder, layerPath, &desc)
			logger.Log().Info("Packed layer",
				zap.String("path", layerPath),
				zap.String("digest", desc.Digest.String()),
			)
			descriptorsForRoot = append(descriptorsForRoot, desc)
		}
	} else {
		logger.Log().Info("No data directory found, skipping data chunk packing")
	}

	// Build manifest with annotations.
	annotations := map[string]string{}
	annotationsFile := filepath.Join(folder, "annotations.json")
	if b, err := os.ReadFile(annotationsFile); err == nil {
		if err := json.Unmarshal(b, &annotations); err != nil {
			return v1.Descriptor{}, fmt.Errorf("failed to unmarshal annotations.json: %w", err)
		}
	} else if !os.IsNotExist(err) {
		logger.Log().Info("No annotations.json found, skipping")
	}
	for k, v := range overrides {
		annotations[k] = v
	}

	rootManifestDescriptor, err := oras.PackManifest(ctx, fs, oras.PackManifestVersion1_1, string(domain.ArtifactTypeRuntimeRoot), oras.PackManifestOptions{
		Layers:              descriptorsForRoot,
		ManifestAnnotations: annotations,
	})
	if err != nil {
		return v1.Descriptor{}, err
	}

	logger.Log().Info("Manifest packed",
		zap.String("digest", rootManifestDescriptor.Digest.String()),
	)

	if err = fs.Tag(ctx, rootManifestDescriptor, tag); err != nil {
		return v1.Descriptor{}, err
	}

	// Upload everything.
	if err := copyToRegistry(ctx, fs, repoInstance, tag, descriptorsForRoot, 3); err != nil {
		return v1.Descriptor{}, err
	}

	return rootManifestDescriptor, nil
}

func (c *OciClient) PushCategory(dir string, repo string, category string) (v1.Descriptor, error) {

	ctx := context.Background()

	// Authenticate before doing any expensive local work.
	repoInstance, err := c.GetRepo(repo)
	if err != nil {
		return v1.Descriptor{}, err
	}
	if err := c.checkPushAccess(ctx, repoInstance); err != nil {
		return v1.Descriptor{}, err
	}

	fs, err := c.newFileStore(dir)
	if err != nil {
		return v1.Descriptor{}, err
	}
	defer fs.Close()

	manifestDescriptors, err := c.createMetaDescriptors(fs, dir, "", DefaultCategoryMarkdownPattern)
	if err != nil {
		return v1.Descriptor{}, err
	}

	rootManifestDescriptor, err := oras.PackManifest(ctx, fs, oras.PackManifestVersion1_1, string(domain.ArtifactTypeRuntimeRoot), oras.PackManifestOptions{
		Layers: manifestDescriptors,
	})
	if err != nil {
		return v1.Descriptor{}, err
	}

	logger.Log().Info("Manifest packed",
		zap.String("digest", rootManifestDescriptor.Digest.String()),
	)

	tag := "druid-category--" + category
	if err = fs.Tag(ctx, rootManifestDescriptor, tag); err != nil {
		return v1.Descriptor{}, err
	}

	if err := copyToRegistry(ctx, fs, repoInstance, tag, manifestDescriptors, 3); err != nil {
		return v1.Descriptor{}, err
	}

	return rootManifestDescriptor, nil
}
