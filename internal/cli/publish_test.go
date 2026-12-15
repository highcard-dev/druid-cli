package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/highcard-dev/druid-cli/internal/publishapi"
)

func TestPublishUsesLocalScrollAndUploadsBeforeFinalize(t *testing.T) {
	const version = "a1111111-1111-4111-8111-111111111111"
	fixturePNG := func(width, height int) string {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	images := map[string]string{"icon": fixturePNG(64, 64), "wallpaper": fixturePNG(160, 90)}
	const wasm = "public/game.wasm"
	const imageID = "a0000000-0000-4000-8000-000000000001"
	const appearance = "  appearance:\n    accentColor: \"#123456\"\n    icon: public/icon.png\n    wallpaper: public/wall.png\n"
	const asset = "public/assets/game icon.png"
	for _, test := range []struct {
		name           string
		asset          string
		volume         bool
		putStatus      int
		want           []string
		wantError      string
		appearance     string
		deployment     bool
		imageStatus    int
		wantAppearance map[string]string
	}{
		{name: "success", asset: asset, putStatus: 200, want: []string{"declare", "game.wasm", "game icon.png", "finalize"}},
		{name: "named volume", asset: asset, volume: true, putStatus: 200, want: []string{"declare", "game.wasm", "game icon.png", "finalize"}},
		{name: "mismatched upload paths", asset: "unexpected.png", want: []string{"declare"}, wantError: "differ"},
		{name: "storage failure", asset: asset, putStatus: 503, want: []string{"declare", "game.wasm"}, wantError: "503"},
		{name: "owner appearance", asset: asset, volume: true, putStatus: 200, appearance: appearance, imageStatus: 201,
			want:           []string{"icon", "wallpaper", "declare", "game.wasm", "game icon.png", "finalize"},
			wantAppearance: map[string]string{"accentColor": "#123456", "iconUploadId": imageID, "wallpaperUploadId": imageID}},
		{name: "color preserves existing images", asset: asset, putStatus: 200, appearance: "  appearance:\n    accentColor: '#123456'\n",
			want: []string{"declare", "game.wasm", "game icon.png", "finalize"}, wantAppearance: map[string]string{"accentColor": "#123456"}},
		{name: "deployment skips appearance", asset: asset, putStatus: 200, appearance: appearance, deployment: true,
			want: []string{"declare", "game.wasm", "game icon.png", "finalize"}},
		{name: "appearance upload fails", asset: asset, appearance: appearance, imageStatus: 400,
			want: []string{"icon"}, wantError: "ui.appearance.icon"},
		{name: "appearance paths stay inside the Scroll", asset: asset, appearance: "  appearance:\n    icon: ../outside.png\n",
			wantError: "relative PNG path"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			scrollPath := filepath.Join(dir, "scroll.yaml")
			ui := "ui:\n  wasm: " + wasm + "\n  assets: [" + asset + "]\n"
			ui += test.appearance
			bundleRoot := ""
			if test.volume {
				ui += "  volume: app\n"
				bundleRoot = "data/app"
			}
			for name, contents := range map[string]string{
				"scroll.yaml":                                ui,
				filepath.Join(bundleRoot, wasm):              "\x00asm\x01\x00\x00\x00",
				filepath.Join(bundleRoot, asset):             "asset bytes",
				filepath.Join(bundleRoot, "public/icon.png"): images["icon"],
				filepath.Join(bundleRoot, "public/wall.png"): images["wallpaper"],
			} {
				local := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(local), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(local, []byte(contents), 0644); err != nil {
					t.Fatal(err)
				}
			}
			token := "fixture"
			if test.deployment {
				token = "fixture." + base64.RawURLEncoding.EncodeToString([]byte(`{"actor":"deployment","aud":"druid:app-publish"}`)) + ".signature"
			}
			var calls []string
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/core/v1/apps/game/appearance/icon", "/core/v1/apps/game/appearance/wallpaper":
					kind := filepath.Base(r.URL.Path)
					calls = append(calls, kind)
					body, err := io.ReadAll(r.Body)
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token ||
						r.Header.Get("Content-Type") != "image/png" || err != nil || string(body) != images[kind] {
						t.Errorf("invalid appearance upload for %s", kind)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(test.imageStatus)
					_ = json.NewEncoder(w).Encode(map[string]string{"uploadId": imageID})
				case "/core/v1/apps/game/bundles":
					calls = append(calls, "declare")
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token {
						t.Error("invalid declaration request")
					}
					var request publishapi.DeclareUiBundleInput
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.WasmPath != wasm || !reflect.DeepEqual(request.Assets, []string{asset}) {
						t.Errorf("got declaration %+v, %v", request, err)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusCreated)
					storage := "http://" + r.Host + "/upload/"
					_ = json.NewEncoder(w).Encode(map[string]any{
						"bundleVersion": version,
						"uploads": []publishapi.UiBundleUpload{
							{Path: wasm, PutUrl: storage + "game.wasm?signature=1"},
							{Path: test.asset, PutUrl: storage + "game%20icon.png?signature=2"},
						},
					})
				case "/upload/game.wasm", "/upload/game icon.png":
					calls = append(calls, filepath.Base(r.URL.Path))
					if r.Method != http.MethodPut || r.Header.Get("Authorization") != "" || r.URL.Query().Get("signature") == "" {
						t.Error("invalid direct upload request")
					}
					body, err := io.ReadAll(r.Body)
					wantType, wantBody := "application/wasm", "\x00asm\x01\x00\x00\x00"
					if strings.HasSuffix(r.URL.Path, ".png") {
						wantType, wantBody = "image/png", "asset bytes"
					}
					if err != nil || string(body) != wantBody || r.Header.Get("Content-Type") != wantType {
						t.Errorf("got body %q and type %q, %v", body, r.Header.Get("Content-Type"), err)
					}
					w.WriteHeader(test.putStatus)
				case "/core/v1/apps/game/bundles/" + version + "/publish":
					calls = append(calls, "finalize")
					if r.Method != http.MethodPut || r.Header.Get("Authorization") != "Bearer "+token {
						t.Error("invalid finalize request")
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					if test.wantAppearance == nil {
						if len(body) != 0 {
							t.Errorf("unexpected finalize body %s", body)
						}
					} else {
						var got map[string]string
						if err := json.Unmarshal(body, &got); err != nil || !reflect.DeepEqual(got, test.wantAppearance) {
							t.Errorf("got finalize body %s, expected %v, %v", body, test.wantAppearance, err)
						}
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"wasmUrl":"https://assets.example/game.wasm"}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer gateway.Close()

			got, err := publishScrollUI(t.Context(), gateway.URL+"/core", token, "game", scrollPath, "")
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("got %v, expected %q", err, test.wantError)
				}
			} else if err != nil || got != "https://assets.example/game.wasm" {
				t.Fatalf("got %q, %v", got, err)
			}
			if !reflect.DeepEqual(calls, test.want) {
				t.Fatalf("got calls %v, want %v", calls, test.want)
			}
		})
	}
}

func TestEndpointOrigin(t *testing.T) {
	for _, path := range []string{"//host", "https://host", "/\\host", "x"} {
		if _, err := externalURL("https://assigned.test", path); err == nil {
			t.Fatal(path)
		}
	}
	if target, err := externalURL("https://assigned.test", "/health?a=1"); err != nil || target != "https://assigned.test/health?a=1" {
		t.Fatal(target, err)
	}
}

func TestLocalValidationRejectsInvalidBundle(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "scroll.yaml")
	for _, test := range []struct{ wasm, extra, reason string }{
		{"not wasm", "", "WASM header"},
		{"\x00asm\x01\x00\x00\x00\x01\x03\x00", "", "truncated WASM section"},
		{"\x00asm\x0d\x00\x01\x00\x01\x80\x80\x80\x80\x10", "", "invalid WASM section length"},
		{"\x00asm\x01\x00\x00\x00", "  assets: [child.wasm]", "child.wasm: invalid WASM header"},
		{"\x00asm\x01\x00\x00\x00", "  assets: [missing.txt]", "missing.txt"},
		{"\x00asm\x01\x00\x00\x00", "  assets: ['bad?.txt']", "invalid or duplicate"},
		{"\x00asm\x01\x00\x00\x00", "  appearance: {icon: bad.png}", "must be a PNG"},
	} {
		for name, data := range map[string]string{manifest: "ui:\n  wasm: app.wasm\n" + test.extra + "\n", filepath.Join(dir, "app.wasm"): test.wasm, filepath.Join(dir, "child.wasm"): "bad wasm", filepath.Join(dir, "bad.png"): "invalid"} {
			if err := os.WriteFile(name, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := validateCommand()
		cmd.SetArgs([]string{"--scroll", manifest})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), test.reason) {
			t.Fatalf("expected %q, got %v", test.reason, err)
		}
	}
}
