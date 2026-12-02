package cli

import (
	"encoding/json"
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

func TestPublishUsesPinnedScrollAndUploadsBeforeFinalize(t *testing.T) {
	const version = "a1111111-1111-4111-8111-111111111111"
	const wasm = "public/game.wasm"
	const asset = "public/assets/game icon.png"
	for _, test := range []struct {
		name      string
		asset     string
		volume    bool
		putStatus int
		want      []string
		wantError string
	}{
		{name: "success", asset: asset, putStatus: 200, want: []string{"declare", "game.wasm", "game icon.png", "finalize"}},
		{name: "named volume", asset: asset, volume: true, putStatus: 200, want: []string{"declare", "game.wasm", "game icon.png", "finalize"}},
		{name: "mismatched release", asset: "unexpected.png", want: []string{"declare"}, wantError: "differ"},
		{name: "storage failure", asset: asset, putStatus: 503, want: []string{"declare", "game.wasm"}, wantError: "503"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			scrollPath := filepath.Join(dir, "scroll.yaml")
			ui := "ui:\n  public:\n    wasm: " + wasm + "\n    assets: [" + asset + "]\n"
			bundleRoot := ""
			if test.volume {
				ui += "    volume: app\n"
				bundleRoot = "data/app"
			}
			for name, contents := range map[string]string{
				"scroll.yaml":                    ui,
				filepath.Join(bundleRoot, wasm):  "wasm bytes",
				filepath.Join(bundleRoot, asset): "asset bytes",
			} {
				local := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(local), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(local, []byte(contents), 0644); err != nil {
					t.Fatal(err)
				}
			}
			digest := "sha256:" + strings.Repeat("a", 64)
			ref := "registry.example/owner/game@" + digest
			var calls []string
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/core/v1/public-uis/game/bundles":
					calls = append(calls, "declare")
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture" {
						t.Error("invalid declaration request")
					}
					var request publishapi.DeclareUiBundleInput
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ScrollRef != ref {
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
					wantType, wantBody := "application/wasm", "wasm bytes"
					if strings.HasSuffix(r.URL.Path, ".png") {
						wantType, wantBody = "image/png", "asset bytes"
					}
					if err != nil || string(body) != wantBody || r.Header.Get("Content-Type") != wantType {
						t.Errorf("got body %q and type %q, %v", body, r.Header.Get("Content-Type"), err)
					}
					w.WriteHeader(test.putStatus)
				case "/core/v1/public-uis/game/bundles/" + version + "/publish":
					calls = append(calls, "finalize")
					if r.Method != http.MethodPut || r.Header.Get("Authorization") != "Bearer fixture" {
						t.Error("invalid finalize request")
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"wasmUrl":"https://assets.example/game.wasm"}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer gateway.Close()

			got, err := publishScrollUI(t.Context(), gateway.URL+"/core", "fixture", ref, scrollPath)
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
