package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
)

func TestUpdateUsesOwnerAPIAndConfirmsInstalledDigest(t *testing.T) {
	old := "sha256:" + strings.Repeat("a", 64)
	want := "sha256:" + strings.Repeat("b", 64)
	artifact := "artifacts.druid.gg/owner/scroll@" + want
	t.Setenv("DRUID_TOKEN_FILE", "")
	t.Setenv("DRUID_API_TOKEN", "owner-jwt")

	var reads, posts int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if got := r.Header.Get("Authorization"); got != "Bearer owner-jwt" {
			t.Errorf("unexpected authorization %q", got)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/id/api/v1/release":
			reads++
			digest := old
			if posts > 0 {
				digest = want
			}
			json.NewEncoder(w).Encode(map[string]string{"digest": digest})
		case r.Method == http.MethodPost && r.URL.Path == "/id/api/v1/release":
			posts++
			var request map[string]string
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			if request["artifact"] != artifact || request["expected_installed_digest"] != old {
				t.Errorf("unexpected update request %v", request)
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	var out bytes.Buffer
	root := &cobra.Command{Use: "druid"}
	registerOperatorCommands(root)
	root.SetOut(&out)
	if err := executeScoped(t.Context(), root, []string{"deployment", "id", "update", artifact, "--operator-url", server.URL}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if reads != 2 || posts != 1 || strings.TrimSpace(out.String()) != artifact {
		t.Fatalf("got %d reads, %d updates, and %q", reads, posts, out.String())
	}
}

func TestUpdateRejectsATag(t *testing.T) {
	root := &cobra.Command{Use: "druid"}
	registerOperatorCommands(root)
	if err := executeScoped(t.Context(), root, []string{"deployment", "id", "update", "artifacts.druid.gg/owner/scroll:latest"}); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("expected pinned artifact error, got %v", err)
	}
}
