package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestArtifactPublicationGateway(t *testing.T) {
	file := filepath.Join(t.TempDir(), "credential.json")
	data, _ := json.Marshal(map[string]string{"AuthURL": authURL(), "Credential": "fixture"})
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DRUID_CREDENTIAL_FILE", file)
	app, id := uuid.NewString(), uuid.NewString()
	artifact := "registry.test/owner/game:1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("expected saved login")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && r.URL.Path == "/operator/api/v1/publish":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 2 || body["appId"] != app || body["artifact"] != artifact {
				t.Errorf("unexpected publication body %v", body)
			}
			w.WriteHeader(http.StatusAccepted)
			json.NewEncoder(w).Encode(publication{ID: id, Status: "Running"})
		case r.Method == "GET" && r.URL.Path == "/operator/api/v1/publish/"+id:
			json.NewEncoder(w).Encode(publication{ID: id, Status: "Failed", Error: "UI build failed"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	run := func(args ...string) (string, error) {
		cmd := artifactPublishCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(append(args, "--publication-url", server.URL+"/operator"))
		err := cmd.Execute()
		return strings.TrimSpace(out.String()), err
	}
	if out, err := run(artifact, "--app", app, "--no-wait"); err != nil || out != id {
		t.Fatal(out, err)
	}
	if _, err := run("status", id); err == nil || !strings.Contains(err.Error(), "UI build failed") {
		t.Fatal(err)
	}
}
