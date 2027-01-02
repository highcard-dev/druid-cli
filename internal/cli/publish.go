package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	"strings"
	"time"

	spec "github.com/highcard-dev/scroll"
	"golang.org/x/sync/errgroup"

	"github.com/highcard-dev/druid-cli/internal/publishapi"
	"github.com/spf13/cobra"
)

func newPublishCommand() *cobra.Command {
	var scrollPath, bundleRoot string
	cmd := &cobra.Command{Use: "publish", Short: "Publish the bundle declared by a Scroll", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			apiURL, err := cmd.Flags().GetString("api-url")
			if err != nil {
				return err
			}
			token, err := druidBearerToken()
			if err != nil {
				return err
			}
			if os.Getenv("DRUID_TOKEN_FILE") == "" {
				cmd.PrintErrln("Direct publication has no linked Scroll and disables remixing. Prefer druid push followed by druid publish. Share source separately after review.")
			}
			wasm, err := publishScrollUI(cmd.Context(), apiURL, token, resourceID(cmd), scrollPath, bundleRoot)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), wasm)
			return err
		}}
	cmd.Flags().StringVar(&scrollPath, "scroll", "scroll.yaml", "Scroll file")
	cmd.Flags().StringVar(&bundleRoot, "bundle-root", "", "Directory containing built bundle files")
	return cmd
}

func publishScrollUI(ctx context.Context, apiURL, token, appID, scrollPath, bundleRoot string) (string, error) {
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
	scroll, err := spec.New().Parse(data)
	if err != nil {
		return "", fmt.Errorf("read Scroll: %w", err)
	}
	if scroll.UI == nil || !strings.HasSuffix(scroll.UI.WASM, ".wasm") {
		return "", errors.New("declare ui.wasm in the Scroll")
	}
	paths := append([]string{scroll.UI.WASM}, scroll.UI.Assets...)
	if len(paths) > 10_000 {
		return "", errors.New("a UI bundle can contain up to 10000 files")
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
		if !spec.ValidVolumeName(volume) {
			return "", fmt.Errorf("invalid UI volume %q", volume)
		}
		volumeRoot, err := root.OpenRoot(filepath.Join(spec.ScrollDataDir, volume))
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
	decl := publishapi.DeclareUiBundleInput{WasmPath: &scroll.UI.WASM, Assets: append([]string{}, scroll.UI.Assets...)}
	var appearance *publishapi.AppAppearanceInput
	if a := scroll.UI.Appearance; a != nil && !isDeploymentPublisher(token) {
		if err := a.Validate(); err != nil {
			return "", err
		}
		if a.AccentColor != "" {
			appearance = &publishapi.AppAppearanceInput{AccentColor: &a.AccentColor}
		}
		enabled := true
		if a.Icon != "" {
			decl.Icon, files[":icon"] = &enabled, a.Icon
		}
		if a.Wallpaper != "" {
			decl.Wallpaper, files[":wallpaper"] = &enabled, a.Wallpaper
		}
	}
	draft, err := core.DeclareAppBundleWithResponse(ctx, appID, decl)
	if err != nil {
		return "", fmt.Errorf("declare UI bundle: %w", err)
	}
	if draft.JSON201 == nil {
		return "", fmt.Errorf("declare UI bundle: Core returned %s", draft.Status())
	}
	if err := uploadBundle(ctx, httpClient, root, files, draft.JSON201.Uploads); err != nil {
		return "", err
	}

	var published *publishapi.PublishAppBundleResponse
	if appearance == nil {
		published, err = core.PublishAppBundleWithBodyWithResponse(ctx, appID, draft.JSON201.BundleVersion.String(), "", nil)
	} else {
		published, err = core.PublishAppBundleWithResponse(ctx, appID, draft.JSON201.BundleVersion.String(), *appearance)
	}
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

// This only selects the client flow. Core verifies the signature and authorizes every request.
func isDeploymentPublisher(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		Actor string `json:"actor"`
		Aud   string `json:"aud"`
	}
	return json.Unmarshal(payload, &claims) == nil && claims.Actor == "deployment" && claims.Aud == "druid:app-publish"
}

func checkBundleFiles(root *os.Root, paths []string) (map[string]string, error) {
	files := make(map[string]string, len(paths))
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
		files[name] = name
	}

	return files, nil
}

func uploadBundle(ctx context.Context, client *http.Client, root *os.Root, files map[string]string, uploads []publishapi.UiBundleUpload) error {
	if len(uploads) != len(files) {
		return errors.New("upload paths differ from the declared bundle")
	}
	for i, upload := range uploads {
		local, ok := files[upload.Path]
		if !ok {
			return errors.New("upload paths differ from the declared bundle")
		}
		uploads[i].Path = local
		delete(files, upload.Path)
		if err := validateHTTPURL(upload.PutUrl); err != nil {
			return fmt.Errorf("invalid upload URL for %q", upload.Path)
		}
	}
	// Preserve sequential, fail-fast publication for small bundles.
	if len(uploads) <= 8 {
		for _, upload := range uploads {
			if err := putBundleFile(ctx, client, root, upload); err != nil {
				return err
			}
		}
		return nil
	}
	group, uploadCtx := errgroup.WithContext(ctx)
	group.SetLimit(8)
	for _, upload := range uploads {
		if uploadCtx.Err() != nil {
			break
		}
		group.Go(func() error { return putBundleFile(uploadCtx, client, root, upload) })
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return ctx.Err()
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
