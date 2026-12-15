package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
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
	"sync/atomic"
	"time"

	spec "github.com/highcard-dev/scroll"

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

	return withBundle(scrollPath, bundleRoot, func(scroll *spec.Definition, root *os.Root, files map[string]struct{}) (string, error) {
		var err error
		httpClient := newAPIHTTPClient(15 * time.Minute)
		core, err := publishapi.NewClientWithResponses(apiURL, publishapi.WithHTTPClient(httpClient),
			publishapi.WithRequestEditorFn(bearerAuthorization(token)))
		if err != nil {
			return "", err
		}
		var appearance *publishapi.AppAppearanceInput
		if scroll.UI.Appearance != nil && !isDeploymentPublisher(token) {
			appearance, err = uploadAppAppearance(ctx, core, appID, root, *scroll.UI.Appearance)
			if err != nil {
				return "", err
			}
		}
		fmt.Fprintln(os.Stderr, "Declaring bundle")
		draft, err := core.DeclareAppBundleWithResponse(ctx, appID, publishapi.DeclareUiBundleInput{
			WasmPath: scroll.UI.WASM,
			Assets:   append([]string{}, scroll.UI.Assets...),
		})
		if err != nil {
			return "", fmt.Errorf("declare UI bundle: %w", err)
		}
		if draft.JSON201 == nil {
			return "", fmt.Errorf("declare UI bundle: Core returned %s", draft.Status())
		}
		if err := uploadBundle(ctx, httpClient, root, files, draft.JSON201.Uploads); err != nil {
			return "", err
		}

		fmt.Fprintln(os.Stderr, "Verifying and activating revision")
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
	})
}

func withBundle(scrollPath, bundleRoot string, run func(*spec.Definition, *os.Root, map[string]struct{}) (string, error)) (string, error) {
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

	for _, file := range paths {
		if strings.HasSuffix(file, ".wasm") {
			if err := checkWasmFile(root, file); err != nil {
				return "", fmt.Errorf("%s: %w", file, err)
			}
		}
	}
	if a := scroll.UI.Appearance; a != nil {
		if err := a.Validate(); err != nil {
			return "", err
		}
		for _, image := range []struct {
			name  string
			limit int64
		}{{a.Icon, 1 << 20}, {a.Wallpaper, 8 << 20}} {
			if image.name == "" {
				continue
			}
			info, err := root.Stat(image.name)
			if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > image.limit {
				return "", fmt.Errorf("missing or invalid appearance file %q", image.name)
			}
			if err := checkPNG(root, image.name, image.limit, image.name == a.Icon); err != nil {
				return "", err
			}
		}
	}
	return run(scroll, root, files)
}

// Check framing for both core modules and components without loading an
// entire guest into memory. The host validates instructions when compiling.
func checkWasmFile(root *os.Root, name string) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || (string(header[:]) != "\x00asm\x01\x00\x00\x00" && string(header[:]) != "\x00asm\x0d\x00\x01\x00") {
		return errors.New("invalid WASM header")
	}
	for {
		id, err := r.ReadByte()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if id > 127 {
			return errors.New("invalid WASM section identifier")
		}
		// Section lengths are unsigned 32-bit LEB128, at most five bytes.
		var size int64
		for shift := 0; ; shift += 7 {
			part, err := r.ReadByte()
			if err != nil || (shift == 28 && part > 15) {
				return errors.New("invalid WASM section length")
			}
			size |= int64(part&127) << shift
			if part < 128 {
				break
			}
		}
		if _, err := io.CopyN(io.Discard, r, size); err != nil {
			return fmt.Errorf("truncated WASM section %d: %w", id, err)
		}
	}
}

func checkPNG(root *os.Root, name string, limit int64, icon bool) error {
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return fmt.Errorf("invalid image %q", name)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%q must be a PNG: %w", name, err)
	}
	if icon && (cfg.Width != cfg.Height || cfg.Width < 64 || cfg.Width > 512) {
		return fmt.Errorf("icon must be square and 64–512 pixels wide")
	}
	if !icon && (cfg.Width <= cfg.Height || cfg.Width > 3840 || cfg.Height > 2160) {
		return fmt.Errorf("wallpaper must be landscape and at most 3840 × 2160 pixels")
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		return fmt.Errorf("invalid PNG %q: %w", name, err)
	}
	return nil
}

func validateCommand() *cobra.Command {
	var manifest, dir string
	cmd := &cobra.Command{Use: "validate", Args: cobra.NoArgs, Short: "Check a local App bundle without login or network", RunE: func(cmd *cobra.Command, _ []string) error {
		_, err := withBundle(manifest, dir, func(scroll *spec.Definition, _ *os.Root, files map[string]struct{}) (string, error) {
			return "", json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"wasmPath": scroll.UI.WASM, "assets": scroll.UI.Assets, "files": len(files)})
		})
		return err
	}}
	cmd.Flags().StringVar(&manifest, "scroll", "scroll.yaml", "App manifest")
	cmd.Flags().StringVar(&dir, "bundle-root", "", "Bundle directory")
	return cmd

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

func uploadAppAppearance(ctx context.Context, core *publishapi.ClientWithResponses, appID string, root *os.Root, appearance spec.UIAppearance) (*publishapi.AppAppearanceInput, error) {
	if appearance == (spec.UIAppearance{}) {
		return nil, nil
	}
	if err := appearance.Validate(); err != nil {
		return nil, err
	}
	input := &publishapi.AppAppearanceInput{}
	if appearance.AccentColor != "" {
		input.AccentColor = &appearance.AccentColor
	}
	for _, image := range []struct {
		kind  publishapi.UploadAppAppearanceImageParamsKind
		file  string
		limit int64
		set   func(publishapi.AppImageUpload)
	}{
		{publishapi.Icon, appearance.Icon, 1 << 20, func(result publishapi.AppImageUpload) { input.IconUploadId = &result.UploadId }},
		{publishapi.Wallpaper, appearance.Wallpaper, 8 << 20, func(result publishapi.AppImageUpload) { input.WallpaperUploadId = &result.UploadId }},
	} {
		if image.file == "" {
			continue
		}
		result, err := uploadAppearanceImage(ctx, core, appID, root, image.kind, image.file, image.limit)
		if err != nil {
			return nil, fmt.Errorf("upload ui.appearance.%s %q: %w", image.kind, image.file, err)
		}
		image.set(result)
	}
	return input, nil
}

func uploadAppearanceImage(ctx context.Context, core *publishapi.ClientWithResponses, appID string, root *os.Root, kind publishapi.UploadAppAppearanceImageParamsKind, path string, limit int64) (publishapi.AppImageUpload, error) {
	fileName := filepath.FromSlash(path)
	info, err := root.Stat(fileName)
	if err != nil {
		return publishapi.AppImageUpload{}, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > limit {
		return publishapi.AppImageUpload{}, fmt.Errorf("expected a regular PNG file up to %d MiB", limit>>20)
	}
	file, err := root.Open(fileName)
	if err != nil {
		return publishapi.AppImageUpload{}, err
	}
	defer file.Close()

	response, err := core.UploadAppAppearanceImageWithBodyWithResponse(ctx, appID, kind, "image/png", io.LimitReader(file, limit+1))
	if err != nil {
		return publishapi.AppImageUpload{}, err
	}
	if response.JSON201 == nil {
		return publishapi.AppImageUpload{}, fmt.Errorf("Core returned %s", response.Status())
	}
	return *response.JSON201, nil
}

var bundlePath = regexp.MustCompile(`^[\p{L}\p{M}\p{N}._~@+ /-]+$`)

func validBundlePath(name string) bool {
	if len(name) > 512 || !fs.ValidPath(name) || name == "." || !bundlePath.MatchString(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.TrimSpace(part) != part {
			return false
		}
	}
	return true
}

func checkBundleFiles(root *os.Root, paths []string) (map[string]struct{}, error) {
	files := make(map[string]struct{}, len(paths))
	for _, name := range paths {
		_, duplicate := files[name]
		if !validBundlePath(name) || duplicate {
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
		return errors.New("upload paths differ from the declared bundle")
	}
	for _, upload := range uploads {
		if _, ok := files[upload.Path]; !ok {
			return errors.New("upload paths differ from the declared bundle")
		}
		delete(files, upload.Path)
		if err := validateHTTPURL(upload.PutUrl); err != nil {
			return fmt.Errorf("invalid upload URL for %q", upload.Path)
		}
	}
	for index, upload := range uploads {
		fmt.Fprintf(os.Stderr, "Uploading %d/%d %q\n", index+1, len(uploads), upload.Path)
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
	var sent atomic.Int64
	var body io.Reader = io.TeeReader(file, uploadCounter{&sent})
	progress, stop := context.WithCancel(ctx)
	defer stop()
	go watchUpload(progress, upload.Path, info.Size(), &sent)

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

type uploadCounter struct{ bytes *atomic.Int64 }

func (c uploadCounter) Write(data []byte) (int, error) {
	c.bytes.Add(int64(len(data)))
	return len(data), nil
}

func watchUpload(ctx context.Context, name string, size int64, sent *atomic.Int64) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var previous int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			done := sent.Load()
			state := "transferring"
			if done == size {
				state = "waiting for storage response"
			} else if done == previous {
				state = "no transfer in the last 5s"
			}
			fmt.Fprintf(os.Stderr, "%q: %d/%d bytes (%s)\n", name, done, size, state)
			previous = done
		}
	}
}
