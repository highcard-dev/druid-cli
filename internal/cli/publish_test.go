package cli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/highcard-dev/druid-cli/internal/publishapi"
)

func TestPublishUsesLocalScrollAndUploadsBeforeFinalize(t *testing.T) {
	const version = "a1111111-1111-4111-8111-111111111111"
	const wasm = "public/game.wasm"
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
			want:           []string{"declare", "game.wasm", "game icon.png", "icon", "wallpaper", "finalize"},
			wantAppearance: map[string]string{"accentColor": "#123456"}},
		{name: "color preserves existing images", asset: asset, putStatus: 200, appearance: "  appearance:\n    accentColor: '#123456'\n",
			want: []string{"declare", "game.wasm", "game icon.png", "finalize"}, wantAppearance: map[string]string{"accentColor": "#123456"}},
		{name: "deployment skips appearance", asset: asset, putStatus: 200, appearance: appearance, deployment: true,
			want: []string{"declare", "game.wasm", "game icon.png", "finalize"}},
		{name: "appearance upload fails", asset: asset, appearance: appearance, putStatus: 200, imageStatus: 400,
			want: []string{"declare", "game.wasm", "game icon.png", "icon"}, wantError: "400"},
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
				filepath.Join(bundleRoot, wasm):              "wasm bytes",
				filepath.Join(bundleRoot, asset):             "asset bytes",
				filepath.Join(bundleRoot, "public/icon.png"): "icon",
				filepath.Join(bundleRoot, "public/wall.png"): "wallpaper",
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
				case "/core/v1/apps/game/bundles":
					calls = append(calls, "declare")
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token {
						t.Error("invalid declaration request")
					}
					var request publishapi.DeclareUiBundleInput
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.WasmPath == nil || *request.WasmPath != wasm || !reflect.DeepEqual(request.Assets, []string{asset}) {
						t.Errorf("got declaration %+v, %v", request, err)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusCreated)
					storage := "http://" + r.Host + "/upload/"
					uploads := []publishapi.UiBundleUpload{
						{Path: wasm, PutUrl: storage + "game.wasm?signature=1"},
						{Path: test.asset, PutUrl: storage + "game%20icon.png?signature=2"},
					}
					if request.Icon != nil && *request.Icon && request.Wallpaper != nil && *request.Wallpaper {
						for _, kind := range []string{"icon", "wallpaper"} {
							uploads = append(uploads, publishapi.UiBundleUpload{Path: ":" + kind, PutUrl: storage + kind + "?signature=3"})
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"bundleVersion": version, "uploads": uploads})
				case "/upload/game.wasm", "/upload/game icon.png", "/upload/icon", "/upload/wallpaper":
					calls = append(calls, filepath.Base(r.URL.Path))
					if r.Method != http.MethodPut || r.Header.Get("Authorization") != "" || r.URL.Query().Get("signature") == "" {
						t.Error("invalid direct upload request")
					}
					body, err := io.ReadAll(r.Body)
					wantType, wantBody := "application/wasm", "wasm bytes"
					status := test.putStatus
					if r.URL.Path == "/upload/icon" || r.URL.Path == "/upload/wallpaper" {
						wantType, wantBody, status = "image/png", filepath.Base(r.URL.Path), test.imageStatus
					} else if strings.HasSuffix(r.URL.Path, ".png") {
						wantType, wantBody = "image/png", "asset bytes"
					}
					if err != nil || string(body) != wantBody || r.Header.Get("Content-Type") != wantType {
						t.Errorf("got body %q and type %q, %v", body, r.Header.Get("Content-Type"), err)
					}
					w.WriteHeader(status)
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

func TestLargeBundleUpload(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "asset.bin"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var active, completed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if active.Add(1) > 8 {
			t.Error("upload concurrency exceeded")
		}
		defer active.Add(-1)
		data, err := io.ReadAll(r.Body)
		if err != nil || string(data) != "sample" {
			t.Error("bad asset upload")
		}
		time.Sleep(time.Millisecond)
		completed.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	files := map[string]string{}
	var uploads []publishapi.UiBundleUpload
	for i := range 267 {
		name := fmt.Sprintf("asset-%d.bin", i)
		files[name] = "asset.bin"
		uploads = append(uploads, publishapi.UiBundleUpload{Path: name, PutUrl: server.URL + "/" + name})
	}
	if err := uploadBundle(t.Context(), server.Client(), root, files, uploads); err != nil {
		t.Fatal(err)
	}
	if completed.Load() != 267 {
		t.Fatalf("uploaded %d files", completed.Load())
	}
}
