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

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	"github.com/spf13/viper"
)

func TestManagedRegistryUsesDruidSessionEvenWithSavedPassword(t *testing.T) {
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
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("registries", []domain.RegistryCredential{{Host: registryHost + "/owner", Username: "old-robot", Password: "old-secret"}})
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

func TestRegistryClientUsesMountedGrant(t *testing.T) {
	var host string
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+host+`/token",service="registry"`)
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/v2/owner/scroll/tags/list" || r.Header.Get("Authorization") != "Bearer job-ticket" {
			t.Error("unexpected registry request")
		}
		_, _ = w.Write([]byte(`{"tags":["latest"]}`))
	}))
	defer reg.Close()
	host = strings.TrimPrefix(reg.URL, "http://")
	t.Setenv("DRUID_REGISTRY_HOST", host)
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")
	t.Setenv("DRUID_CREDENTIAL_FILE", t.TempDir())
	path := filepath.Join(t.TempDir(), "grant")
	t.Setenv("DRUID_REGISTRY_TOKEN_FILE", path)
	for _, registry := range []string{host, "other.example"} {
		data, _ := json.Marshal(map[string]string{"registry": registry, "token": "job-ticket"})
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		repo, err := registryClientFor("push").GetRepo(host + "/owner/scroll")
		if err != nil {
			t.Fatal(err)
		}
		err = repo.Tags(context.Background(), "", func([]string) error { return nil })
		if (err == nil) != (registry == host) {
			t.Fatalf("registry %s: %v", registry, err)
		}
	}
}

func TestThirdPartyRobotLoginAndMountedGrantRotation(t *testing.T) {
	const repository = "owner/scroll"
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("storage received registry credentials")
		}
		w.Write([]byte("blob"))
	}))
	defer storage.Close()
	var host string
	var expected string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			u, p, ok := r.BasicAuth()
			if !ok || u != "robot" || p != "secret" {
				w.WriteHeader(401)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"token":"robot-ticket"}`))
		case "/v2/", "/v2/" + repository + "/tags/list":
			authorization := r.Header.Get("Authorization")
			if authorization == "" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+host+`/token",service="registry"`)
				w.WriteHeader(401)
				return
			}
			if authorization != "Bearer "+expected {
				w.WriteHeader(401)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"tags":["latest"]}`))
		case "/redirect":
			http.Redirect(w, r, storage.URL, http.StatusTemporaryRedirect)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	host = strings.TrimPrefix(server.URL, "http://")
	t.Setenv("DRUID_REGISTRY_HOST", "artifacts.druid.gg")
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")
	t.Setenv("DRUID_REGISTRY_TOKEN_FILE", "")
	// Use an empty local key store so the configured robot is the only login.
	t.Setenv("DRUID_CREDENTIAL_FILE", filepath.Join(t.TempDir(), "session"))
	previousUser, previousHost, previousPassword := registryUser, registryHost, registryPassword
	t.Cleanup(func() {
		registryUser, registryHost, registryPassword = previousUser, previousHost, previousPassword
		viper.Reset()
	})
	viper.Reset()
	config := filepath.Join(t.TempDir(), "druid.yaml")
	if err := os.WriteFile(config, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	viper.SetConfigFile(config)
	if err := viper.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	registryHost, registryUser, registryPassword = "https://artifacts.druid.gg/owner", "robot", "secret"
	if err := LoginCommand.RunE(LoginCommand, nil); err == nil || !strings.Contains(err.Error(), "use druid login") {
		t.Fatalf("managed login must use Better Auth: %v", err)
	}

	registryHost = host + "/owner"
	expected = "robot-ticket"
	if err := LoginCommand.RunE(LoginCommand, nil); err != nil {
		t.Fatal(err)
	}
	robot, err := registryClientFor("push").GetRepo(host + "/" + repository)
	if err != nil {
		t.Fatal(err)
	}
	accept := func([]string) error { return nil }
	if err := robot.Tags(context.Background(), "", accept); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(t.TempDir(), "grant.json")
	t.Setenv("DRUID_REGISTRY_HOST", host)
	t.Setenv("DRUID_REGISTRY_TOKEN_FILE", file)
	job := registryClientFor("push")
	if _, err := job.GetRepo("other.example/" + repository); err == nil {
		t.Fatal("mounted grant accepted a different registry")
	}
	repo, err := job.GetRepo(host + "/" + repository)
	if err != nil {
		t.Fatal(err)
	}
	for _, ticket := range []string{"first", "renewed"} {
		expected = ticket
		value, _ := json.Marshal(map[string]string{"registry": host, "token": ticket})
		if err := os.WriteFile(file, value, 0600); err != nil {
			t.Fatal(err)
		}
		if err := repo.Tags(context.Background(), "", accept); err != nil {
			t.Fatalf("rotated token failed: %v", err)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/redirect", nil)
	resp, err := repo.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	expected = "robot-ticket"
	if err := repo.Tags(context.Background(), "", accept); err == nil {
		t.Fatal("missing job grant fell back to robot")
	}
}
