package cli

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderCreationJob(t *testing.T) {
	op, app := uuid.NewString(), uuid.NewString()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/core/v1/apps/providers/create" || r.Header.Get("Authorization") != "Bearer job" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 2 || body["operationId"] != op || body["name"] != "Dock" {
			t.Errorf("invalid input %v", body)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"id":"%s"}`, app)
	}))
	defer s.Close()
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("job\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DRUID_API_URL", s.URL+"/core")
	t.Setenv("DRUID_APP_ID", "")
	t.Setenv("DRUID_TOKEN_FILE", "")
	args := []string{"platform", "create-provider", "--operation", op, "--name", "Dock"}
	if _, err := runScopedCommand(t, args...); err == nil {
		t.Fatal("missing job identity")
	}
	t.Setenv("DRUID_TOKEN_FILE", file)
	for range 2 {
		if out, err := runScopedCommand(t, args...); err != nil || strings.TrimSpace(out) != app {
			t.Fatalf("output %q, error %v", out, err)
		}
	}
	t.Setenv("DRUID_APP_ID", app)
	if _, err := runScopedCommand(t, args...); err == nil {
		t.Fatal("accepted targeted job")
	}
}
