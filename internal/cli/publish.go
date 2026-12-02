package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	"github.com/highcard-dev/druid-cli/internal/publishapi"
	"github.com/highcard-dev/druid-cli/internal/utils"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v2"
)

var pinnedScrollDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func newPublishCommand() *cobra.Command {
	var release, scrollPath, bundleRoot string
	cmd := &cobra.Command{Use: "publish <app-id>", Short: "Publish the bundle declared by a Scroll", Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			apiURL, err := cmd.Flags().GetString("api-url")
			if err != nil {
				return err
			}
			token, err := druidBearerToken()
			if err != nil {
				return err
			}
			wasm, err := publishScrollUI(cmd.Context(), apiURL, token, args[0], release, scrollPath, bundleRoot)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), wasm)
			return err
		}}
	cmd.Flags().StringVar(&release, "release", os.Getenv("DRUID_SCROLL_RELEASE"), "Pinned Scroll OCI reference")
	cmd.Flags().StringVar(&scrollPath, "scroll", "scroll.yaml", "Scroll file")
	cmd.Flags().StringVar(&bundleRoot, "bundle-root", "", "Directory containing built bundle files")
	return cmd
}

func publishScrollUI(ctx context.Context, apiURL, token, appID, release, scrollPath, bundleRoot string) (string, error) {
	repository, digest, kind := utils.ParseArtifactRef(release)
	if kind != utils.ArtifactRefKindDigest || !pinnedScrollDigest.MatchString(digest) ||
		strings.Count(repository, "/") != 2 || strings.Contains(repository, "@") {
		return "", errors.New("set --release to an owned Scroll reference in the form registry/owner/slug@sha256:<digest>")
	}
	if err := validateHTTPURL(apiURL); err != nil {
		return "", fmt.Errorf("set --api-url or DRUID_API_URL: %w", err)
	}
	if token = strings.TrimSpace(token); token == "" {
		return "", errors.New("set DRUID_API_TOKEN to a Druid bearer token")
	}

	data, err := os.ReadFile(scrollPath)
	if err != nil {
		return "", err
	}
	rootPath := filepath.Dir(scrollPath)
	var scroll struct {
		UI *domain.UIPackageDeclaration `yaml:"ui"`
	}
	if err := yaml.Unmarshal(data, &scroll); err != nil {
		return "", fmt.Errorf("read Scroll: %w", err)
	}
	if scroll.UI == nil || !strings.HasSuffix(scroll.UI.WASM, ".wasm") {
		return "", errors.New("declare ui.wasm in the Scroll")
	}
	paths := append([]string{scroll.UI.WASM}, scroll.UI.Assets...)
	if len(paths) > 64 {
		return "", errors.New("a UI bundle can contain up to 64 files")
	}
	if bundleRoot != "" {
		rootPath = bundleRoot
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if volume := scroll.UI.Volume; volume != "" && bundleRoot == "" {
		if !domain.ValidVolumeName(volume) {
			return "", fmt.Errorf("invalid UI volume %q", volume)
		}
		volumeRoot, err := root.OpenRoot(filepath.Join(domain.ScrollDataDir, volume))
		if err != nil {
			return "", fmt.Errorf("open UI volume %q: %w", volume, err)
		}
		defer volumeRoot.Close()
		root = volumeRoot
	}

	files, err := checkBundleFiles(root, paths)
	if err != nil {
		return "", err
	}

	httpClient := newAPIHTTPClient(15 * time.Minute)
	core, err := publishapi.NewClientWithResponses(apiURL, publishapi.WithHTTPClient(httpClient),
		publishapi.WithRequestEditorFn(bearerAuthorization(token)))
	if err != nil {
		return "", err
	}
	draft, err := core.DeclareAppBundleWithResponse(ctx, appID, publishapi.DeclareUiBundleInput{ScrollRef: release})
	if err != nil {
		return "", fmt.Errorf("declare UI bundle: %w", err)
	}
	if draft.JSON201 == nil {
		return "", fmt.Errorf("declare UI bundle: Core returned %s", draft.Status())
	}
	if err := uploadBundle(ctx, httpClient, root, files, draft.JSON201.Uploads); err != nil {
		return "", err
	}

	published, err := core.PublishAppBundleWithResponse(ctx, appID, draft.JSON201.BundleVersion.String())
	if err != nil {
		return "", fmt.Errorf("finalize UI bundle: %w", err)
	}
	if published.JSON200 == nil {
		return "", fmt.Errorf("finalize UI bundle: Core returned %s", published.Status())
	}
	if published.JSON200.WasmUrl == nil {
		return "", errors.New("Core returned an unpublished revision")
	}
	return *published.JSON200.WasmUrl, nil
}

func checkBundleFiles(root *os.Root, paths []string) (map[string]struct{}, error) {
	files := make(map[string]struct{}, len(paths))
	for _, name := range paths {
		_, duplicate := files[name]
		if !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, '\\') || duplicate {
			return nil, fmt.Errorf("invalid or duplicate bundle path %q", name)
		}
		info, err := root.Stat(filepath.FromSlash(name))
		if err != nil {
			return nil, fmt.Errorf("find declared bundle file %q: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("declared bundle path %q is not a regular file", name)
		}
		files[name] = struct{}{}
	}

	return files, nil
}

func uploadBundle(ctx context.Context, client *http.Client, root *os.Root, files map[string]struct{}, uploads []publishapi.UiBundleUpload) error {
	if len(uploads) != len(files) {
		return errors.New("local Scroll files differ from the pinned release")
	}
	for _, upload := range uploads {
		if _, ok := files[upload.Path]; !ok {
			return errors.New("local Scroll files differ from the pinned release")
		}
		delete(files, upload.Path)
		if err := validateHTTPURL(upload.PutUrl); err != nil {
			return fmt.Errorf("invalid upload URL for %q", upload.Path)
		}
	}
	for _, upload := range uploads {
		if err := putBundleFile(ctx, client, root, upload); err != nil {
			return err
		}
	}

	return nil
}

func validateHTTPURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("expected an HTTP or HTTPS URL")
	}
	return nil
}

func putBundleFile(ctx context.Context, client *http.Client, root *os.Root, upload publishapi.UiBundleUpload) error {
	file, err := root.Open(filepath.FromSlash(upload.Path))
	if err != nil {
		return fmt.Errorf("open %q: %w", upload.Path, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat %q: %w", upload.Path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("declared bundle path %q is not a regular file", upload.Path)
	}
	var body io.Reader = file
	if info.Size() == 0 {
		body = http.NoBody
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, upload.PutUrl, body)
	if err != nil {
		return fmt.Errorf("could not create upload request for %q", upload.Path)
	}
	contentType := mime.TypeByExtension(path.Ext(upload.Path))
	switch {
	case strings.HasSuffix(upload.Path, ".wasm"):
		contentType = "application/wasm"
	case contentType == "":
		contentType = "application/octet-stream"
	}
	request.Header.Set("Content-Type", contentType)
	request.ContentLength = info.Size()

	response, err := client.Do(request)
	if err != nil {
		// url.Error contains the signed URL. Preserve only the underlying cause.
		var requestError *url.Error
		if errors.As(err, &requestError) {
			err = requestError.Err
		}
		return fmt.Errorf("upload %q: %w", upload.Path, err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("upload %q: storage returned %s", upload.Path, response.Status)
	}
	return nil
}
