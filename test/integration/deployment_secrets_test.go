//go:build integration

package integration_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/highcard-dev/daemon/internal/core/domain"
	runtimebackend "github.com/highcard-dev/daemon/internal/runtime"
	runtimedocker "github.com/highcard-dev/daemon/internal/runtime/docker"
	runtimekubernetes "github.com/highcard-dev/daemon/internal/runtime/kubernetes"
	"github.com/highcard-dev/daemon/test/integration/internal/e2e"
)

// Seed installed runtime metadata, then exercise the real host command queue,
// backend, container / Pod environment and direct owner API on either runtime.
func TestDeploymentSecretLifecycleRealRuntime(t *testing.T) {
	backend := os.Getenv("DRUID_TEST_SECRET_RUNTIME")
	if backend != "docker" && backend != "kubernetes" {
		t.Skip("set DRUID_TEST_SECRET_RUNTIME=docker or kubernetes")
	}
	id := "s" + uuid.NewString()[:8]
	state := t.TempDir()
	opts := []runtimebackend.Option{runtimebackend.WithDockerConfig(runtimedocker.Config{WorkerImage: "busybox:1.36", Storage: runtimedocker.StorageBind, BindRoot: filepath.Join(state, "roots")})}
	management := fmt.Sprintf("127.0.0.1:%d", e2e.FreePort(t))
	public := fmt.Sprintf("127.0.0.1:%d", e2e.FreePort(t))
	jwksURL, tokenFor := secretOwnerFixture(t)
	owner := "owner-" + id
	ownerToken := tokenFor(owner)
	daemonArgs := []string{"--listen", management, "--public-listen", public, "--auth-jwks-url", jwksURL, "--unsafe-allow-unauthenticated-management"}
	namespace := "druid-secrets-" + id
	if backend == "kubernetes" {
		cfg := os.Getenv("KUBECONFIG")
		if cfg == "" {
			t.Fatal("set KUBECONFIG to an isolated kind or k3d cluster")
		}
		selected := strings.TrimSpace(e2e.Run(t, "kubectl", "config", "current-context"))
		if !strings.HasPrefix(selected, "kind-") && !strings.HasPrefix(selected, "k3d-") {
			t.Fatal("isolated kind or k3d cluster required")
		}
		e2e.Run(t, "kubectl", "create", "namespace", namespace)
		t.Cleanup(func() { e2e.Run(t, "kubectl", "delete", "namespace", namespace, "--wait=false") })
		daemonArgs = append(daemonArgs, "--k8s-namespace", namespace, "--k8s-kubeconfig", cfg, "--k8s-pull-image", "busybox:1.36")
		opts = []runtimebackend.Option{runtimebackend.WithKubernetesConfig(runtimekubernetes.Config{Namespace: namespace, Kubeconfig: cfg, PullImage: "busybox:1.36"})}
	} else {
		daemonArgs = append(daemonArgs, "--docker-storage", "bind", "--docker-bind-root", filepath.Join(state, "roots"), "--docker-worker-image", "busybox:1.36")
	}
	rt, err := runtimebackend.NewRuntime(backend, state, opts...)
	if err != nil {
		t.Fatal(err)
	}
	root := rt.Store.Root(id)
	if backend == "kubernetes" {
		pvc := strings.TrimPrefix(root, "k8s://"+namespace+"/")
		applySecretFixture(t, state, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": map[string]string{"name": pvc, "namespace": namespace}, "spec": map[string]any{"accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]string{"storage": "16Mi"}}}})
	} else if err := os.MkdirAll(strings.TrimPrefix(root, "docker-bind://"), 0700); err != nil {
		t.Fatal(err)
	}
	const manifest = `name: secret-test
desc: deployment-secret integration fixture
version: 1.0.0
app_version: test
secrets:
  - name: API_KEY
  - {name: LABEL, default: fallback}
commands:
  check:
    procedures:
      - image: busybox:1.36
        command: [sh, -ec, "printenv API_KEY | grep -qx fixture-one && printenv LABEL | grep -qx fallback && ! printenv HIDDEN"]
  fail:
    procedures:
      - image: busybox:1.36
        command: [sh, -ec, "printenv API_KEY | tee /dev/termination-log; exit 11"]
  rotated:
    procedures:
      - image: busybox:1.36
        command: [sh, -ec, "printenv API_KEY | grep -qx fixture-two && printenv LABEL | grep -qx '' && ! printenv HIDDEN"]
`
	parsed, err := domain.NewScrollFromBytes("", []byte(manifest))
	if err != nil {
		t.Fatal(err)
	}
	installed := &domain.RuntimeScroll{ID: id, OwnerID: owner, Root: root, ScrollYAML: manifest, ScrollName: id, InstalledReleaseState: domain.InstalledReleaseReady, ArtifactDigest: "fixture-v1"}
	installed.Secrets.AcceptManifest(&parsed.File)
	if err := rt.Store.CreateScroll(installed); err != nil {
		t.Fatal(err)
	}
	bins := e2e.BuildBinaries(t)
	socket := filepath.Join(os.TempDir(), "druid-secret-test-"+id+".sock")
	t.Cleanup(func() { os.Remove(socket) })
	logs := e2e.StartDaemon(t, bins, backend, socket, state, daemonArgs, nil)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("test daemon logs:\n%s", logs.String())
		}
	})
	e2e.WaitHTTP(t, "http://"+management+"/api/v1/health")
	route := "/api/v1/scrolls/" + id
	t.Cleanup(func() { e2e.UnixJSONRequest(t, socket, http.MethodDelete, route+"?purge_data=true", "") })
	command := func(name string, want int) string {
		t.Helper()
		return e2e.UnixJSONRequest(t, socket, http.MethodPost, route+"/commands/"+name+"?sync=true", "", want)
	}
	ownerRoute := "http://" + public + "/" + id + "/api/v1/secrets"
	value := []byte(`{"API_KEY":"fixture-one","HIDDEN":"never-injected"}`)
	secretHTTP(t, http.MethodPut, ownerRoute, "", value, http.StatusUnauthorized)
	secretHTTP(t, http.MethodPut, ownerRoute, tokenFor("another-owner"), value, http.StatusForbidden)
	secretHTTP(t, http.MethodPut, "http://"+management+route+"/secrets", "", value, http.StatusForbidden)
	secretHTTP(t, http.MethodPut, ownerRoute, ownerToken, value, http.StatusNoContent)
	body := secretHTTP(t, http.MethodGet, ownerRoute, ownerToken, nil, http.StatusOK)
	var metadata domain.DeploymentSecretMetadata
	if err := json.Unmarshal(body, &metadata); err != nil || strings.Join(metadata.Keys, ",") != "API_KEY,HIDDEN" || len(metadata.Declarations) != 2 || bytes.Contains(body, []byte("fixture-one")) || bytes.Contains(body, []byte("never-injected")) {
		t.Fatal("unexpected deployment secret metadata")
	}
	command("check", http.StatusOK)
	replace := exec.CommandContext(t.Context(), bins.Druid, "--daemon-socket", socket, "secrets", "replace", id)
	replace.Env = append(os.Environ(), "HOME="+bins.Home)
	replace.Stdin = strings.NewReader(`{"API_KEY":"fixture-two","LABEL":"","HIDDEN":"never-injected"}`)
	if out, err := replace.CombinedOutput(); err != nil {
		t.Fatalf("secrets replace: %s (%v)", out, err)
	}
	command("rotated", http.StatusOK)
	if result := command("fail", http.StatusInternalServerError); strings.Contains(result, "fixture-two") {
		t.Fatal("runtime diagnostics exposed container output")
	}
	// New ad hoc definitions have no access even when replacing an artifact command.
	shadow, err := json.Marshal(domain.CommandInstructionSet{Procedures: []*domain.Procedure{{Image: "busybox:1.36", Command: []string{"sh", "-ec", "! printenv API_KEY && ! printenv LABEL && ! printenv HIDDEN"}}}})
	if err != nil {
		t.Fatal(err)
	}
	secretHTTP(t, http.MethodPut, "http://"+public+"/"+id+"/api/v1/scroll/commands/rotated", ownerToken, shadow, http.StatusNoContent)
	command("rotated", http.StatusOK)
	secretHTTP(t, http.MethodPut, ownerRoute, ownerToken, []byte(`{}`), http.StatusNoContent)
	if result := command("check", http.StatusInternalServerError); !strings.Contains(result, "API_KEY") || strings.Contains(result, "fixture-two") {
		t.Fatal("missing-key diagnostic must identify only the absent key")
	}
}

func applySecretFixture(t *testing.T, dir string, object map[string]any) {
	t.Helper()
	e2e.Run(t, "kubectl", "create", "-f", writeSecretFixture(t, dir, object))
}
func writeSecretFixture(t *testing.T, dir string, object map[string]any) string {
	t.Helper()
	data, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func secretHTTP(t *testing.T, method, url, token string, body []byte, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d", method, url, res.StatusCode, want)
	}
	return data
}

func secretOwnerFixture(t *testing.T) (string, func(string) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "fixture-key"
	jwks := map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(jwks); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, func(subject string) string {
		t.Helper()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"sub": subject, "exp": time.Now().Add(time.Hour).Unix()})
		token.Header["kid"] = kid
		signed, err := token.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
}
