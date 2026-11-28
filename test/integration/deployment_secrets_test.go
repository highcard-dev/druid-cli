//go:build integration

package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/highcard-dev/daemon/internal/core/domain"
	runtimebackend "github.com/highcard-dev/daemon/internal/runtime"
	runtimedocker "github.com/highcard-dev/daemon/internal/runtime/docker"
	runtimekubernetes "github.com/highcard-dev/daemon/internal/runtime/kubernetes"
	"github.com/highcard-dev/daemon/internal/utils"
	"github.com/highcard-dev/daemon/test/integration/internal/e2e"
)

// Seed installed runtime metadata, then exercise the real host command queue,
// backend, container / Pod env and replacement paths. Kubernetes requires the
// operator CRD and an explicitly selected disposable kind or k3d context.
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
	daemonArgs := []string{"--listen", management, "--public-listen", public, "--unsafe-allow-unauthenticated-management", "--unsafe-allow-unauthenticated-public"}
	var operatorToken string
	namespace := "druid-secrets-" + id
	ownerUID := uuid.NewString()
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
		owner := map[string]any{"apiVersion": "druid.highcard.dev/v1", "kind": "ScrollDeployment", "metadata": map[string]string{"name": id, "namespace": namespace}, "spec": map[string]any{"scroll": map[string]string{"jwksServer": "http://fixture.invalid"}}}
		applySecretFixture(t, state, owner)
		ownerUID = strings.TrimSpace(e2e.Run(t, "kubectl", "-n", namespace, "get", "scrolldeployment", id, "-o", "jsonpath={.metadata.uid}"))
		e2e.Run(t, "kubectl", "-n", namespace, "create", "serviceaccount", "fixture-operator")
		applySecretFixture(t, state, map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]string{"name": "operator", "namespace": namespace}, "spec": map[string]any{"serviceAccountName": "fixture-operator", "containers": []any{map[string]any{"name": "fixture", "image": "busybox:1.36", "command": []string{"sleep", "300"}}}}})
		operatorToken = strings.TrimSpace(e2e.Run(t, "kubectl", "-n", namespace, "create", "token", "fixture-operator", "--bound-object-kind=Pod", "--bound-object-name=operator", "--audience=druid-cli"))
		daemonArgs = append(daemonArgs, "--k8s-namespace", namespace, "--k8s-kubeconfig", cfg, "--k8s-pull-image", "busybox:1.36", "--k8s-operator-service-account", namespace+"/fixture-operator")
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
	installed := &domain.RuntimeScroll{ID: id, Root: root, ScrollYAML: manifest, ScrollName: id, InstalledReleaseState: domain.InstalledReleaseReady, ArtifactDigest: "fixture-v1"}
	installed.Secrets.AcceptManifest(&parsed.File)
	if err := rt.Store.CreateScroll(installed); err != nil {
		t.Fatal(err)
	}
	bins := e2e.BuildBinaries(t)
	socket := filepath.Join(os.TempDir(), "druid-secret-test-"+id+".sock")
	t.Cleanup(func() { os.Remove(socket) })
	e2e.StartDaemon(t, bins, backend, socket, state, daemonArgs, nil)
	route := "/api/v1/scrolls/" + id
	t.Cleanup(func() { e2e.UnixJSONRequest(t, socket, http.MethodDelete, route+"?purge_data=true", "") })
	command := func(name string, want int) string {
		t.Helper()
		return e2e.UnixJSONRequest(t, socket, http.MethodPost, route+"/commands/"+name+"?sync=true", "", want)
	}
	apply := func(generation int64, overrides map[string]string) {
		t.Helper()
		binding := domain.DeploymentSecretBinding{DeploymentUID: ownerUID, Generation: generation}
		if backend == "kubernetes" {
			binding.SourceName = id + "-user-defined"
			meta := map[string]any{"name": binding.SourceName, "namespace": namespace, "ownerReferences": []any{map[string]any{"apiVersion": "druid.highcard.dev/v1", "kind": "ScrollDeployment", "name": id, "uid": ownerUID, "controller": true}}, "annotations": map[string]string{"druid.gg/secret-generation": fmt.Sprint(generation)}}
			// A replace writes the entire Secret, including removed keys.
			source := map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": meta, "stringData": overrides}
			if generation == 1 {
				applySecretFixture(t, state, source)
			} else {
				meta["resourceVersion"] = strings.TrimSpace(e2e.Run(t, "kubectl", "-n", namespace, "get", "secret", binding.SourceName, "-o", "jsonpath={.metadata.resourceVersion}"))
				p := writeSecretFixture(t, state, source)
				e2e.Run(t, "kubectl", "replace", "-f", p)
			}
			overrides = nil
		}
		payload := map[string]any{"deployment_uid": ownerUID, "generation": generation}
		if backend == "kubernetes" {
			payload["source_name"] = binding.SourceName
		} else {
			payload["overrides"] = overrides
		}
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		secretHTTP(t, http.MethodPut, "http://"+management+route+"/secrets", "", data, http.StatusForbidden)
		if backend == "kubernetes" {
			secretHTTP(t, http.MethodPut, "http://"+management+route+"/secrets", operatorToken, data, http.StatusNoContent)
		} else {
			e2e.UnixJSONRequest(t, utils.DockerSecretSyncSocketPath(state), http.MethodPut, route+"/secrets", string(data), http.StatusNoContent)
		}
	}
	apply(1, map[string]string{"API_KEY": "fixture-one", "HIDDEN": "never-injected"})
	command("check", http.StatusOK)
	apply(2, map[string]string{"API_KEY": "fixture-two", "LABEL": "", "HIDDEN": "never-injected"})
	command("rotated", http.StatusOK)
	if result := command("fail", http.StatusInternalServerError); strings.Contains(result, "fixture-two") {
		t.Fatal("runtime diagnostics exposed container output")
	}
	// New ad hoc definitions have no access even when replacing an artifact command.
	shadow, err := json.Marshal(domain.CommandInstructionSet{Procedures: []*domain.Procedure{{Image: "busybox:1.36", Command: []string{"sh", "-ec", "! printenv API_KEY && ! printenv LABEL && ! printenv HIDDEN"}}}})
	if err != nil {
		t.Fatal(err)
	}
	secretHTTP(t, http.MethodPut, "http://"+public+"/"+id+"/api/v1/scroll/commands/rotated", "", shadow, http.StatusNoContent)
	command("rotated", http.StatusOK)
	apply(3, map[string]string{})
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

func secretHTTP(t *testing.T, method, url, token string, body []byte, want int) {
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
	io.Copy(io.Discard, res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d", method, url, res.StatusCode, want)
	}
}
