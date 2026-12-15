package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	spec "github.com/highcard-dev/scroll"

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	"github.com/highcard-dev/druid-cli/internal/utils"
	"github.com/highcard-dev/druid-cli/internal/utils/logger"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"go.uber.org/zap"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/errcode"
	"oras.land/oras-go/v2/registry/remote/retry"
)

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
	if managed && c.sessionToken != nil {
		repo.Client = &renewingClient{client: auth.Client{Client: httpClient, Cache: auth.NewCache(), Credential: func(ctx context.Context, host string) (auth.Credential, error) {
			if host != c.sessionHost {
				return auth.EmptyCredential, nil
			}
			token, err := c.sessionToken(ctx, repo.Reference.Repository)
			return auth.Credential{AccessToken: token}, err
		}}}
		return repo, nil
	}
	cred, _ := c.credentialStore.CredentialForRepo(repoUrl)
	if cred.Username == "" || cred.Password == "" {
		logger.Log().Debug("No configured registry credentials")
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

	manifestDescriptor, err := repoInstance.Resolve(ctx, ref)
	if err != nil {
		return err
	}
	if progress != nil {
		progress.Mode.Store(domain.SnapshotProgressModeRestore)
		defer progress.Mode.Store(domain.SnapshotProgressModeIdle)
	}
	err = spec.New().Extract(ctx, repoInstance, manifestDescriptor, dir, spec.ExtractOptions{SkipData: !includeData, Progress: func(done, total int) {
		if progress != nil {
			progress.Percentage.Store(int64(done * 100 / total))
		}
	}})
	if err != nil {
		return err
	}
	if progress != nil {
		progress.Percentage.Store(100)
	}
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
	filePath = strings.TrimPrefix(filePath, "./")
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
	data, err := spec.New().ReadFile(ctx, repoInstance, rootDesc, filePath)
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

// pushBlobWithRetry pushes a single blob from src to dst, retrying up to
// maxRetries times on transient failures. bytesUploaded is updated in
// real-time as data is streamed. Returns (true, nil) when the blob already
// exists in the destination and was skipped.
func pushBlobWithRetry(ctx context.Context, src content.Fetcher, dst *remote.Repository, desc v1.Descriptor, maxRetries int, bytesUploaded *atomic.Int64) (bool, error) {
	baseline := bytesUploaded.Load()
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			bytesUploaded.Store(baseline)
		}

		exists, err := dst.Exists(ctx, desc)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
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
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(backoff):
			}
		}
	}
	return false, fmt.Errorf("failed after %d attempts: %w", maxRetries+1, lastErr)
}

// copyToRegistry handles progress tracking, per-layer retries, and the
// final manifest push via oras.Copy. It is shared by Push and PushCategory.
func copyToRegistry(ctx context.Context, fs oras.ReadOnlyTarget, repo *remote.Repository, tag string, layers []v1.Descriptor, maxRetries int) error {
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

func (c *OciClient) Push(folder string, repo string, tag string, overrides map[string]string, packMeta bool, scrollFile *spec.Definition) (v1.Descriptor, error) {
	return c.PushWithOptions(folder, repo, tag, overrides, packMeta, scrollFile, TransferOptions{})
}

func (c *OciClient) PushWithOptions(folder string, repo string, tag string, overrides map[string]string, packMeta bool, scrollFile *spec.Definition, options TransferOptions) (v1.Descriptor, error) {
	ctx := context.Background()

	// Authenticate before doing any expensive local work.
	repoInstance, err := c.GetRepo(repo)
	if err != nil {
		return v1.Descriptor{}, err
	}
	if err := c.checkPushAccess(ctx, repoInstance); err != nil {
		return v1.Descriptor{}, err
	}

	opts := spec.PlanOptions{Strict: true, IncludeMeta: packMeta}
	if options.PreserveReleaseManifest {
		opts.Mode = spec.Snapshot
		opts.PreserveReleaseManifest = true
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return v1.Descriptor{}, err
	}
	defer root.Close()
	if scrollFile == nil {
		scrollFile, err = spec.New().Load(folder)
		if err != nil {
			return v1.Descriptor{}, err
		}
	}
	plan, err := spec.New().Plan(ctx, scrollFile, root.FS(), opts)
	if err != nil {
		return v1.Descriptor{}, err
	}
	for _, d := range plan.Diagnostics {
		logger.Log().Warn(d.Message, zap.String("path", d.Path), zap.String("hint", d.Hint))
	}
	if err := plan.Diagnostics.Err(); err != nil {
		return v1.Descriptor{}, err
	}
	for _, layer := range plan.Layers {
		logger.Log().Info("Packaging layer", zap.String("path", layer.Path), zap.Int64("bytes", layer.Size), zap.Int("entries", len(layer.Files)))
	}
	return c.uploadPlan(ctx, repoInstance, tag, overrides, plan)
}
func (c *OciClient) uploadPlan(ctx context.Context, repo *remote.Repository, tag string, overrides map[string]string, plan *spec.Plan) (v1.Descriptor, error) {
	dir, err := os.MkdirTemp("", "scroll-oci-*")
	if err != nil {
		return v1.Descriptor{}, err
	}
	defer os.RemoveAll(dir)
	store, err := oci.New(dir)
	if err != nil {
		return v1.Descriptor{}, err
	}
	desc, err := spec.New().Pack(ctx, plan, store, spec.PackOptions{Annotations: overrides, PreserveTimes: c.disableTarReproducible})
	if err != nil {
		return v1.Descriptor{}, err
	}
	if err = store.Tag(ctx, desc, tag); err != nil {
		return v1.Descriptor{}, err
	}
	b, err := content.FetchAll(ctx, store, desc)
	if err != nil {
		return v1.Descriptor{}, err
	}
	var manifest v1.Manifest
	if err = json.Unmarshal(b, &manifest); err != nil {
		return v1.Descriptor{}, err
	}
	return desc, copyToRegistry(ctx, store, repo, tag, manifest.Layers, 3)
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

	root, err := os.OpenRoot(dir)
	if err != nil {
		return v1.Descriptor{}, err
	}
	defer root.Close()
	plan, err := spec.New().Plan(ctx, nil, root.FS(), spec.PlanOptions{Mode: spec.Category})
	if err != nil {
		return v1.Descriptor{}, err
	}
	if err = plan.Diagnostics.Err(); err != nil {
		return v1.Descriptor{}, err
	}
	return c.uploadPlan(ctx, repoInstance, "druid-category--"+category, nil, plan)
}

// Invalidate the challenged credential for subsequent requests. Streaming
// uploads must be reopened by pushBlobWithRetry, never replayed mid-stream.
type renewingClient struct {
	mu     sync.Mutex
	client auth.Client
}

func (c *renewingClient) Do(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	res, err := client.Do(req)
	if err == nil && res.StatusCode == http.StatusUnauthorized {
		c.mu.Lock()
		c.client.Cache = auth.NewCache()
		client.Cache = c.client.Cache
		c.mu.Unlock()
		if req.Body == nil && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
			res.Body.Close()
			return client.Do(req.Clone(req.Context()))
		}
	}
	return res, err
}
