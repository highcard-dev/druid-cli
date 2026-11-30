//go:build integration && kubernetes

package kubernetes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/highcard-dev/daemon/test/integration/internal/e2e"
)

func TestKubernetesBackendCLIComplexLifecycle(t *testing.T) {
	requireKubernetes(t)
	bins := e2e.BuildBinaries(t)
	port := e2e.FreePort(t)
	routePort := e2e.FreePort(t)
	callbackPort := e2e.FreePort(t)
	managementPort := e2e.FreePort(t)
	registryPort := e2e.StartRegistry(t)
	containerHost := e2e.DockerHostAddress(t)
	suffix := fmt.Sprintf("%x", time.Now().UnixNano())[:10]
	namespace := "druid-cli-e2e-" + suffix
	name := "k8s-cli-" + suffix
	fixture := e2e.WriteFixture(t, filepath.Join(t.TempDir(), "scroll"), name, port, routePort)
	fixtureYAML, err := os.ReadFile(filepath.Join(fixture.Dir, "scroll.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	fixtureYAML = []byte(strings.Replace(string(fixtureYAML), "        expectedPorts:", "        readiness: {kind: http, port: http, path: /env.txt, periodSeconds: 1, timeoutSeconds: 1, failureThreshold: 1}\n        expectedPorts:", 1))
	fixtureYAML = append(fixtureYAML, []byte("\nchunks:\n  - name: finite\n    path: finite.txt\n    skip_update: true\n  - name: version\n    path: version.txt\n")...)
	if err := os.WriteFile(filepath.Join(fixture.Dir, "scroll.yaml"), fixtureYAML, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(fixture.Dir, "data"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFixtureData := func(file, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(fixture.Dir, "data", file), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeFixtureData("finite.txt", "initial")
	writeFixtureData("version.txt", "v1")
	workerImage := e2e.BuildDockerImage(t, "druid-cli-e2e:"+name)
	importImageIntoCurrentCluster(t, workerImage)
	pushArtifact := fmt.Sprintf("127.0.0.1:%d/druid-e2e/%s:v1", registryPort, name)
	runtimeArtifact := fmt.Sprintf("%s:%d/druid-e2e/%s:v1", containerHost, registryPort, name)
	e2e.RunEnv(t, []string{"DRUID_REGISTRY_PLAIN_HTTP=true", "HOME=" + bins.Home}, bins.Druid, "push", pushArtifact, fixture.Dir)

	e2e.Run(t, "kubectl", "create", "namespace", namespace)
	t.Cleanup(func() {
		e2e.Run(t, "kubectl", "delete", "namespace", namespace, "--ignore-not-found=true", "--wait=false")
	})
	kubeconfig := writeCurrentKubeconfig(t)

	socket := filepath.Join(os.TempDir(), fmt.Sprintf("druid-k8s-%d.sock", time.Now().UnixNano()))
	t.Cleanup(func() { _ = os.Remove(socket) })
	stateDir := filepath.Join(t.TempDir(), "state")
	logs := e2e.StartDaemon(t, bins, "kubernetes", socket, stateDir, []string{
		"--k8s-namespace", namespace,
		"--k8s-kubeconfig", kubeconfig,
		"--k8s-pull-image", workerImage,
		"--worker-callback-listen", fmt.Sprintf(":%d", callbackPort),
		"--worker-callback-url", fmt.Sprintf("http://%s:%d", containerHost, callbackPort),
		"--listen", fmt.Sprintf(":%d", managementPort),
		"--unsafe-allow-unauthenticated-management",
	}, []string{"DRUID_REGISTRY_PLAIN_HTTP=true"})
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("druid daemon logs:\n%s", logs.String())
		}
	})

	created := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "create", "-p", fmt.Sprintf("%d:http", fixture.RoutePort), runtimeArtifact, fixture.Name)
	if created.Status != "created" {
		t.Fatalf("created status = %s, want created", created.Status)
	}
	rootPrefix := "k8s://" + namespace + "/"
	if !strings.HasPrefix(created.Root, rootPrefix) {
		t.Fatalf("created root = %s, want %s<pvc>", created.Root, rootPrefix)
	}
	pvc := strings.TrimPrefix(created.Root, rootPrefix)
	targets := e2e.RunClientJSON[[]e2e.RuntimeRoutingTarget](t, bins, socket, "routing", "targets", created.ID)
	target := findTarget(t, targets, fixture)
	if target.Namespace != namespace || target.Port != fixture.Port {
		t.Fatalf("target = %#v, want namespace %s port %d", target, namespace, fixture.Port)
	}

	started := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "start", created.ID)
	if started.Status != "running" {
		t.Fatalf("started status = %s, want running", started.Status)
	}

	localPort := e2e.FreePort(t)
	waitServiceExists(t, namespace, target.ServiceName)
	waitRuntimePodReady(t, namespace, pvc)
	forward := startPortForward(t, namespace, target.ServiceName, localPort, fixture.Port)
	t.Cleanup(forward)
	body := e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/env.txt", localPort))
	env := e2e.ParseEnv(body)
	e2e.AssertRuntimeEnv(t, env, fixture, "kubernetes", created.ID)
	if env["USER_ENV"] != "fixture" {
		t.Fatalf("USER_ENV = %q, want fixture", env["USER_ENV"])
	}

	// A Pod port-forward bypasses Service readiness. Check real Service traffic
	// from inside the cluster while the same physical Pod continues to serve.
	pod := strings.TrimSpace(e2e.Run(t, "kubectl", "get", "pod", "-n", namespace, "-l", "druid.gg/procedure="+fixture.ServeProc, "-o", "jsonpath={.items[0].metadata.name}"))
	serviceURL := fmt.Sprintf("http://%s:%d/index.txt", target.ServiceName, fixture.Port)
	for _, ready := range []bool{false, true} {
		from, to := "/site/env.txt", "/site/readiness-paused"
		if ready {
			from, to = to, from
		}
		e2e.Run(t, "kubectl", "exec", "-n", namespace, pod, "--", "mv", from, to)
		e2e.Run(t, "kubectl", "wait", "-n", namespace, "pod/"+pod, fmt.Sprintf("--for=condition=Ready=%t", ready), "--timeout=40s")
		deadline := time.Now().Add(25 * time.Second)
		for {
			_, err := kubectlOutput("exec", "-n", namespace, pod, "--", "wget", "-T", "1", "-qO-", serviceURL)
			if (err == nil) == ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("Kubernetes Service failed to converge to ready=%v", ready)
			}
			time.Sleep(200 * time.Millisecond)
		}
		wantState := "notReady"
		if ready {
			wantState = "ready"
		}
		for {
			report := e2e.UnixJSONRequest(t, socket, "GET", "/api/v1/scrolls/"+created.ID+"/ports", "")
			if strings.Contains(report, `"state":"`+wantState+`"`) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("readiness missing: %s", report)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/commands/record?sync=true", "")

	_ = e2e.RunClientJSON[[]e2e.RuntimePortStatus](t, bins, socket, "ports", created.ID)
	deadline := time.Now().Add(30 * time.Second)
	var statuses []e2e.RuntimePortStatus
	for time.Now().Before(deadline) {
		requestServiceFromRuntimePod(t, namespace, pvc, fixture.ServeProc, target.ServiceName, fixture.Port)
		time.Sleep(1 * time.Second)
		statuses = e2e.RunClientJSON[[]e2e.RuntimePortStatus](t, bins, socket, "ports", created.ID)
		if status, ok := findRuntimePortStatus(statuses, fixture); ok && status.Source == "kubernetes-pod-stats" && status.RXBytes != nil && status.TXBytes != nil && status.TrafficBytes != nil && *status.TrafficBytes > 0 && status.TrafficOK != nil && *status.TrafficOK {
			break
		}
	}
	assertKubernetesPort(t, statuses, fixture)

	if got := readPVCFile(t, namespace, pvc, "data/finite.txt"); !strings.Contains(got, "finite-ok") {
		t.Fatalf("finite file = %q, want finite-ok", got)
	}
	recordEnv := e2e.ParseEnv(readPVCFile(t, namespace, pvc, "data/record-env.txt"))
	e2e.AssertRuntimeEnv(t, recordEnv, fixture, "kubernetes", created.ID)
	if recordEnv["USER_ENV"] != "finite" {
		t.Fatalf("record USER_ENV = %q, want finite", recordEnv["USER_ENV"])
	}

	stopped := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "stop", created.ID)
	if stopped.Status != "stopped" {
		t.Fatalf("stopped status = %s, want stopped", stopped.Status)
	}
	waitKubernetesResourcesGone(t, namespace, pvc, "statefulset,job,pod")

	// Exercise actual changed workers against an isolated PVC/registry, without
	// consuming any canonical local ReservedPorts or touching user deployments.
	releasePath := "/api/v1/scrolls/" + created.ID + "/release"
	readRelease := func() map[string]string {
		t.Helper()
		var release map[string]string
		if err := json.Unmarshal([]byte(e2e.UnixJSONRequest(t, socket, http.MethodGet, releasePath, "")), &release); err != nil {
			t.Fatal(err)
		}
		return release
	}
	originalRelease := readRelease()
	originalManifest := readPVCFile(t, namespace, pvc, "manifest.json")
	backupArtifact := strings.TrimSuffix(runtimeArtifact, ":v1") + "-backup:v1"
	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/backup", fmt.Sprintf(`{"artifact":%q}`, backupArtifact))
	// The accepted release makes the previously published HTTP listener private.
	v2Manifest := strings.Replace(string(fixtureYAML), "  - name: http\n    protocol: http", "  - name: http\n    visibility: private\n    protocol: http", 1)
	if err := os.WriteFile(filepath.Join(fixture.Dir, "scroll.yaml"), []byte(v2Manifest), 0644); err != nil {
		t.Fatal(err)
	}
	writeFixtureData("version.txt", "v2")
	writeFixtureData("finite.txt", "upstream replacement must not win")
	e2e.RunEnv(t, []string{"DRUID_REGISTRY_PLAIN_HTTP=true"}, bins.Druid, "push", pushArtifact, fixture.Dir)
	acceptedDigest := resolveRegistryCandidate(t, fmt.Sprintf("http://127.0.0.1:%d/v2/druid-e2e/%s/manifests/v1", registryPort, name))
	// Move the tag again after acceptance: update must still install v2.
	writeFixtureData("version.txt", "v3-unaccepted")
	e2e.RunEnv(t, []string{"DRUID_REGISTRY_PLAIN_HTTP=true"}, bins.Druid, "push", pushArtifact, fixture.Dir)
	acceptedArtifact := strings.TrimSuffix(runtimeArtifact, ":v1") + "@" + acceptedDigest
	updatePath := "/api/v1/scrolls/" + created.ID + "/update"
	acceptedBody := fmt.Sprintf(`{"artifact":%q,"expected_installed_digest":%q}`, acceptedArtifact, originalRelease["digest"])
	var updated struct {
		Routing []struct {
			PortName string `json:"port_name"`
		} `json:"routing"`
	}
	if err := json.Unmarshal([]byte(e2e.UnixJSONRequest(t, socket, http.MethodPost, updatePath, acceptedBody)), &updated); err != nil {
		t.Fatal(err)
	}
	for _, assignment := range updated.Routing {
		if assignment.PortName == "http" {
			t.Fatal("updated private port retained its public assignment")
		}
	}
	for _, candidate := range e2e.RunClientJSON[[]e2e.RuntimeRoutingTarget](t, bins, socket, "routing", "targets", created.ID) {
		if candidate.PortName == "http" || candidate.PortName == "health" {
			t.Fatalf("private target still published: %s", candidate.PortName)
		}
	}
	// A concurrent restore/update invalidates an earlier acceptance. The
	// precondition is checked against the actual PVC before any mutation.
	e2e.UnixJSONRequest(t, socket, http.MethodPost, updatePath, acceptedBody, http.StatusConflict)
	if got := readPVCFile(t, namespace, pvc, "data/version.txt"); strings.TrimSpace(got) != "v2" {
		t.Fatalf("update followed moved tag: %q", got)
	}
	if got := readPVCFile(t, namespace, pvc, "data/finite.txt"); !strings.Contains(got, "finite-ok") {
		t.Fatalf("update overwrote protected state: %q", got)
	}
	if got := readRelease(); got["digest"] != acceptedDigest {
		t.Fatalf("installed release=%v, want %s", got, acceptedDigest)
	}
	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/restore", fmt.Sprintf(`{"artifact":%q,"restart":false}`, backupArtifact))
	if got := readPVCFile(t, namespace, pvc, "data/version.txt"); strings.TrimSpace(got) != "v1" {
		t.Fatalf("restore contents=%q", got)
	}
	if got := readPVCFile(t, namespace, pvc, "data/record-env.txt"); !strings.Contains(got, "USER_ENV=finite") {
		t.Fatalf("backup omitted runtime-created data outside release chunks: %q", got)
	}
	if got := readPVCFile(t, namespace, pvc, "manifest.json"); got != originalManifest {
		t.Fatal("restore changed original installed descriptor bytes")
	}
	if got := readRelease(); got["digest"] != originalRelease["digest"] {
		t.Fatalf("restored release=%v, want %v", got, originalRelease)
	}
	deleted := e2e.RunClient(t, bins, socket, "delete", created.ID)
	if !strings.Contains(deleted, `"status": "deleted"`) {
		t.Fatalf("delete response = %s, want deleted status", deleted)
	}
	waitKubernetesResourcesGone(t, namespace, pvc, "service")
	privateName := name + "-private"
	privateDir := filepath.Join(t.TempDir(), "private")
	e2e.WritePrivateService(t, privateDir, privateName)
	privateRef := fmt.Sprintf("/druid-e2e/%s:v1", privateName)
	e2e.RunEnv(t, []string{"DRUID_REGISTRY_PLAIN_HTTP=true", "HOME=" + bins.Home}, bins.Druid, "push", fmt.Sprintf("127.0.0.1:%d%s", registryPort, privateRef), privateDir)
	e2e.CheckPrivateService(t, bins, socket, fmt.Sprintf("%s:%d%s", containerHost, registryPort, privateRef), privateName, func(scroll e2e.RuntimeScroll) {
		selector := "druid.gg/scroll-id=" + strings.TrimPrefix(scroll.Root, "k8s://"+namespace+"/")
		types := strings.TrimSpace(e2e.Run(t, "kubectl", "-n", namespace, "get", "service", "-l", selector, "-o", "jsonpath={.items[*].spec.type}"))
		if types != "ClusterIP" {
			t.Fatalf("private service types = %s", types)
		}
	})
}

func requestServiceFromRuntimePod(t *testing.T, namespace string, pvc string, procedure string, service string, port int) {
	t.Helper()
	selector := "app.kubernetes.io/managed-by=druid,druid.gg/scroll-id=" + pvc + ",druid.gg/procedure=" + procedure
	pod, err := kubectlOutput("get", "pod", "-n", namespace, "-l", selector, "-o", "jsonpath={.items[0].metadata.name}")
	if err != nil {
		t.Fatalf("get runtime pod: %v: %s", err, pod)
	}
	if out, err := kubectlOutput("exec", "-n", namespace, strings.TrimSpace(pod), "--", "wget", "-qO-", fmt.Sprintf("http://%s:%d/index.txt", service, port)); err != nil {
		t.Fatalf("request runtime service: %v: %s", err, out)
	}
}

func requireKubernetes(t *testing.T) {
	t.Helper()
	e2e.RequireCommand(t, "kubectl")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "kubectl", "cluster-info")
	if out, err := cmd.CombinedOutput(); err != nil {
		if os.Getenv("CI") == "" {
			t.Skipf("Kubernetes cluster is required for this integration test: %v\n%s", err, out)
		}
		t.Fatalf("Kubernetes cluster is required for this integration test: %v\n%s", err, out)
	}
}

func importImageIntoCurrentCluster(t *testing.T, image string) {
	t.Helper()
	contextName := strings.TrimSpace(e2e.Run(t, "kubectl", "config", "current-context"))
	switch {
	case strings.HasPrefix(contextName, "k3d-"):
		cluster := strings.TrimPrefix(contextName, "k3d-")
		e2e.Run(t, "k3d", "image", "import", image, "--cluster", cluster)
	case strings.HasPrefix(contextName, "kind-"):
		cluster := strings.TrimPrefix(contextName, "kind-")
		e2e.Run(t, kindBinary(t), "load", "docker-image", image, "--name", cluster)
	}
}

func kindBinary(t *testing.T) string {
	t.Helper()
	if path, err := exec.LookPath("kind"); err == nil {
		return path
	}
	out, err := exec.Command("go", "env", "GOPATH").Output()
	if err != nil {
		t.Fatalf("find kind binary: kind is not in PATH and go env GOPATH failed: %v", err)
	}
	path := filepath.Join(strings.TrimSpace(string(out)), "bin", "kind")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("find kind binary: %v", err)
	}
	return path
}

func applyManifest(t *testing.T, manifest string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := os.WriteFile(path, []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	e2e.Run(t, "kubectl", "apply", "-f", path)
}

func writeCurrentKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	data := e2e.Run(t, "kubectl", "config", "view", "--raw", "--minify", "--flatten")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func findTarget(t *testing.T, targets []e2e.RuntimeRoutingTarget, fixture e2e.Fixture) e2e.RuntimeRoutingTarget {
	t.Helper()
	for _, target := range targets {
		if target.PortName == "http" && target.Procedure == fixture.ServeProc {
			return target
		}
	}
	t.Fatalf("http target for %s not found in %#v", fixture.ServeProc, targets)
	return e2e.RuntimeRoutingTarget{}
}

func startPortForward(t *testing.T, namespace string, service string, localPort int, remotePort int) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "kubectl", "port-forward", "-n", namespace, "svc/"+service, fmt.Sprintf("%d:%d", localPort, remotePort))
	var logs e2e.LockedBuffer
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start kubectl port-forward: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(logs.String(), "Forwarding from") {
			return func() {
				cancel()
				_ = cmd.Wait()
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	_ = cmd.Wait()
	t.Fatalf("kubectl port-forward did not become ready:\n%s", logs.String())
	return func() {}
}

func waitServiceExists(t *testing.T, namespace string, service string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := kubectlOutput("get", "service", "-n", namespace, service); err == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	out, _ := kubectlOutput("get", "service", "-n", namespace, "-o", "name")
	t.Fatalf("service %s did not appear; services:\n%s", service, out)
}

func waitRuntimePodReady(t *testing.T, namespace string, pvc string) {
	t.Helper()
	selector := "app.kubernetes.io/managed-by=druid,druid.gg/scroll-id=" + pvc
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		out, err := kubectlOutput("get", "pod", "-n", namespace, "-l", selector, "-o", "jsonpath={.items[0].status.phase}")
		if err == nil && strings.TrimSpace(out) == "Running" {
			if _, waitErr := kubectlOutput("wait", "-n", namespace, "--for=condition=Ready", "pod", "-l", selector, "--timeout=10s"); waitErr == nil {
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	out, _ := kubectlOutput("get", "pod", "-n", namespace, "-l", selector, "-o", "wide")
	t.Fatalf("runtime pod did not become ready:\n%s", out)
}

func assertKubernetesPort(t *testing.T, statuses []e2e.RuntimePortStatus, fixture e2e.Fixture) {
	t.Helper()
	status, ok := findRuntimePortStatus(statuses, fixture)
	if !ok {
		t.Fatalf("http port for %s not found in %#v", fixture.ServeProc, statuses)
	}
	if !status.Bound {
		t.Fatalf("port status = %#v, want bound", status)
	}
	if status.Port != fixture.Port {
		t.Fatalf("service port = %d, want %d in status %#v", status.Port, fixture.Port, status)
	}
	if status.Source != "kubernetes-pod-stats" {
		t.Fatalf("source = %s, want kubernetes-pod-stats in status %#v", status.Source, status)
	}
	if status.RXBytes == nil || status.TXBytes == nil || status.TrafficBytes == nil {
		t.Fatalf("traffic counters missing in status %#v", status)
	}
	if *status.TrafficBytes == 0 || status.TrafficOK == nil || !*status.TrafficOK {
		t.Fatalf("traffic status = %#v, want positive traffic and traffic_ok=true", status)
	}
}

func findRuntimePortStatus(statuses []e2e.RuntimePortStatus, fixture e2e.Fixture) (e2e.RuntimePortStatus, bool) {
	for _, status := range statuses {
		if status.Name == "http" && status.Procedure == fixture.ServeProc {
			return status, true
		}
	}
	return e2e.RuntimePortStatus{}, false
}

func readPVCFile(t *testing.T, namespace string, pvc string, relativePath string) string {
	t.Helper()
	pod := "read-" + strings.ReplaceAll(relativePath, "/", "-") + "-" + fmt.Sprintf("%x", time.Now().UnixNano())[:8]
	applyManifest(t, fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: %s
  namespace: %s
spec:
  restartPolicy: Never
  containers:
    - name: read
      image: busybox:1.36
      command: ["sh", "-c", "cat /runtime/%s"]
      volumeMounts:
        - name: runtime
          mountPath: /runtime
  volumes:
    - name: runtime
      persistentVolumeClaim:
        claimName: %s
`, pod, namespace, relativePath, pvc))
	defer e2e.Run(t, "kubectl", "delete", "pod", "-n", namespace, pod, "--ignore-not-found=true", "--wait=false")
	waitPodSucceeded(t, namespace, pod)
	return e2e.Run(t, "kubectl", "logs", "-n", namespace, pod)
}

func waitPodSucceeded(t *testing.T, namespace string, pod string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		out, err := kubectlOutput("get", "pod", "-n", namespace, pod, "-o", "jsonpath={.status.phase}")
		phase := strings.TrimSpace(out)
		if err == nil && phase == "Succeeded" {
			return
		}
		if err == nil && phase == "Failed" {
			logs, _ := kubectlOutput("logs", "-n", namespace, pod)
			t.Fatalf("pod %s failed:\n%s", pod, logs)
		}
		time.Sleep(500 * time.Millisecond)
	}
	logs, _ := kubectlOutput("logs", "-n", namespace, pod)
	t.Fatalf("pod %s did not succeed:\n%s", pod, logs)
}

func kubectlOutput(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "kubectl", args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func waitKubernetesResourcesGone(t *testing.T, namespace string, pvc string, resource string) {
	t.Helper()
	selector := "app.kubernetes.io/managed-by=druid,druid.gg/scroll-id=" + pvc
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		out := e2e.Run(t, "kubectl", "get", resource, "-n", namespace, "-l", selector, "-o", "name", "--ignore-not-found=true")
		if strings.TrimSpace(out) == "" {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	out := e2e.Run(t, "kubectl", "get", resource, "-n", namespace, "-l", selector, "-o", "name", "--ignore-not-found=true")
	t.Fatalf("kubernetes %s still exist:\n%s", resource, out)
}
