package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryClientExchangesDruidSession(t *testing.T) {
	const repository = "owner/scroll"
	var registryHost string
	received := make(chan string, 2)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/v1/registry/token" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer druid_fixture" {
			w.WriteHeader(400)
			return
		}
		var request map[string]string
		if json.NewDecoder(r.Body).Decode(&request) != nil || request["repository"] != repository || request["action"] != "push" {
			w.WriteHeader(403)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"registry": registryHost, "token": "repository-ticket"})
	}))
	defer app.Close()
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/"+repository+"/tags/list" {
			w.WriteHeader(404)
			return
		}
		authorization := r.Header.Get("Authorization")
		if authorization == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+app.URL+`/unexpected",service="registry"`)
			w.WriteHeader(401)
			return
		}
		received <- authorization
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"owner/scroll","tags":["latest"]}`))
	}))
	defer storage.Close()
	registryHost = strings.TrimPrefix(storage.URL, "http://")
	t.Setenv("DRUID_REGISTRY_HOST", registryHost)
	t.Setenv("DRUID_AUTH_URL", app.URL+"/auth/v2")
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")
	file := filepath.Join(t.TempDir(), "session")
	t.Setenv("DRUID_CREDENTIAL_FILE", file)
	data, _ := json.Marshal(map[string]string{"AuthURL": authURL(), "Credential": "druid_fixture"})
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	repo, err := registryClientFor("push").GetRepo(registryHost + "/" + repository)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Tags(context.Background(), "", func([]string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	select {
	case header := <-received:
		if header != "Bearer repository-ticket" {
			t.Error("unexpected credential at registry")
		}
	default:
		t.Error("missing authenticated request")
	}
}

func TestPublicRegistryPullWithoutLogin(t *testing.T) {
	var registryURL string
	const path = "/v2/team/public-scroll/tags/list"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.Header.Get("Authorization") != "" || r.URL.Query().Get("scope") != "repository:team/public-scroll:pull" {
				t.Error("expected anonymous, repository-scoped exchange")
			}
			_, _ = w.Write([]byte(`{"token":"anonymous-pull"}`))
		case path:
			if r.Header.Get("Authorization") != "Bearer anonymous-pull" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+registryURL+`/token",service="registry",scope="repository:team/public-scroll:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"name":"team/public-scroll","tags":["latest"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	registryURL = server.URL
	host := strings.TrimPrefix(registryURL, "http://")
	t.Setenv("DRUID_REGISTRY_HOST", host)
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")
	// An unreadable credential store must allow the normal anonymous challenge.
	t.Setenv("DRUID_CREDENTIAL_FILE", t.TempDir())
	repo, err := registryClientFor("pull").GetRepo(host + "/team/public-scroll")
	if err != nil {
		t.Fatal(err)
	}
	var tags []string
	err = repo.Tags(context.Background(), "", func(page []string) error {
		tags = append(tags, page...)
		return nil
	})
	if err != nil || len(tags) != 1 || tags[0] != "latest" {
		t.Fatalf("anonymous pull returned %v, %v", tags, err)
	}
}
