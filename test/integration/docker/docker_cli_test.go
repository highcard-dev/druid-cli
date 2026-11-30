//go:build integration && docker

package docker_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	dockerruntime "github.com/highcard-dev/daemon/internal/runtime/docker"
	"github.com/highcard-dev/daemon/internal/utils/logger"
	"github.com/highcard-dev/daemon/test/integration/internal/e2e"
	"go.uber.org/zap"
)

func TestDockerBackendCLIComplexLifecycle(t *testing.T) {
	e2e.RequireDocker(t)
	bins := e2e.BuildBinaries(t)
	port := e2e.FreePort(t)
	routePort := e2e.FreePort(t)
	callbackPort := e2e.FreePort(t)
	name := fmt.Sprintf("docker-cli-%d", time.Now().UnixNano())
	fixture := e2e.WriteFixture(t, filepath.Join(t.TempDir(), "scroll"), name, port, routePort)
	manifest, err := os.OpenFile(filepath.Join(fixture.Dir, "scroll.yaml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manifest.WriteString("\nsecrets: [{name: FIXTURE_KEY}]\n"); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Close(); err != nil {
		t.Fatal(err)
	}
	workerImage := e2e.BuildDockerImage(t, "druid-cli-e2e:"+name)
	containerHost := e2e.DockerHostAddress(t)

	socket := filepath.Join(os.TempDir(), fmt.Sprintf("druid-docker-%d.sock", time.Now().UnixNano()))
	t.Cleanup(func() { _ = os.Remove(socket) })
	stateDir := filepath.Join(t.TempDir(), "state")
	logs := e2e.StartDaemon(t, bins, "docker", socket, stateDir, []string{
		"--docker-worker-image", workerImage,
		"--docker-storage", "bind",
		"--docker-bind-root", filepath.Join(stateDir, "scrolls"),
		"--worker-callback-listen", fmt.Sprintf(":%d", callbackPort),
		"--worker-callback-url", fmt.Sprintf("http://%s:%d", containerHost, callbackPort),
		"--unsafe-allow-unauthenticated-management",
	}, nil)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("druid daemon logs:\n%s", logs.String())
		}
	})

	created := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "create", "-p", fmt.Sprintf("%d:http", fixture.RoutePort), fixture.Dir, fixture.Name)
	if created.Status != "created" {
		t.Fatalf("created status = %s, want created", created.Status)
	}

	secretRoute := "/api/v1/scrolls/" + created.ID + "/secrets"
	first := `{"FIXTURE_KEY":"fixture-initial"}`
	e2e.UnixJSONRequest(t, socket, http.MethodPut, secretRoute, first, http.StatusNoContent)
	started := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "start", created.ID)
	if started.Status != "running" {
		t.Fatalf("started status = %s, want running", started.Status)
	}
	body := e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/env.txt", fixture.RoutePort))
	env := e2e.ParseEnv(body)
	e2e.AssertRuntimeEnv(t, env, fixture, "docker", created.ID)
	if env["USER_ENV"] != "fixture" {
		t.Fatalf("USER_ENV = %q, want fixture", env["USER_ENV"])
	}

	if env["FIXTURE_KEY"] != "fixture-initial" {
		t.Fatal("serving container did not receive initial override")
	}
	second := `{"FIXTURE_KEY":"fixture-rotated"}`
	e2e.UnixJSONRequest(t, socket, http.MethodPut, secretRoute, second, http.StatusNoContent)
	_ = e2e.RunClientJSON[[]e2e.RuntimePortStatus](t, bins, socket, "ports", created.ID)
	_ = e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/index.txt", fixture.RoutePort))
	time.Sleep(500 * time.Millisecond)
	statuses := e2e.RunClientJSON[[]e2e.RuntimePortStatus](t, bins, socket, "ports", created.ID)
	assertPortBound(t, statuses, fixture)

	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/commands/record?sync=true", "")
	root := strings.TrimPrefix(created.Root, "docker-bind://")
	if got := readDockerRootFile(t, root, "data/finite.txt"); !strings.Contains(got, "finite-ok") {
		t.Fatalf("finite file = %q, want finite-ok", got)
	}
	recordEnv := e2e.ParseEnv(readDockerRootFile(t, root, "data/record-env.txt"))
	e2e.AssertRuntimeEnv(t, recordEnv, fixture, "docker", created.ID)
	if recordEnv["USER_ENV"] != "finite" {
		t.Fatalf("record USER_ENV = %q, want finite", recordEnv["USER_ENV"])
	}

	if recordEnv["FIXTURE_KEY"] != "fixture-rotated" {
		t.Fatal("new command did not receive rotated override")
	}
	if stillServing := e2e.ParseEnv(e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/env.txt", fixture.RoutePort))); stillServing["FIXTURE_KEY"] != "fixture-initial" {
		t.Fatal("rotation replaced a serving container")
	}
	e2e.RunClient(t, bins, socket, "stop", created.ID)
	waitDockerContainersGone(t, fixture.ServeProc, fixture.RecordProc)
	deleted := e2e.UnixJSONRequest(t, socket, http.MethodDelete, "/api/v1/scrolls/"+created.ID+"?purge_data=true", "")
	if !strings.Contains(deleted, `"status":"deleted"`) {
		t.Fatalf("delete response = %s, want deleted status", deleted)
	}
	privateName := name + "-private"
	privateDir := filepath.Join(t.TempDir(), "private")
	e2e.WritePrivateService(t, privateDir, privateName)
	e2e.CheckPrivateService(t, bins, socket, privateDir, privateName, func(scroll e2e.RuntimeScroll) {
		containerID := strings.TrimSpace(e2e.Run(t, "docker", "ps", "-q", "--filter", "label=druid.runtime-id="+scroll.ID, "--filter", "label=druid.command=serve"))
		if containerID == "" {
			t.Fatal("private producer missing")
		}
		if bindings := strings.TrimSpace(e2e.Run(t, "docker", "port", containerID)); bindings != "" {
			t.Fatalf("private producer has host bindings: %s", bindings)
		}
	})
}

func TestDockerBackendVolumeStorageWorkerLifecycleBackupRestore(t *testing.T) {
	e2e.RequireDocker(t)
	bins := e2e.BuildBinaries(t)
	port := e2e.FreePort(t)
	routePort := e2e.FreePort(t)
	callbackPort := e2e.FreePort(t)
	registryPort := e2e.StartRegistry(t)
	containerHost := e2e.DockerHostAddress(t)
	name := fmt.Sprintf("docker-volume-%d", time.Now().UnixNano())
	fixture := e2e.WriteFixture(t, filepath.Join(t.TempDir(), "scroll"), name, port, routePort)
	workerImage := e2e.BuildDockerImage(t, "druid-cli-e2e:"+name)

	pushArtifact := fmt.Sprintf("127.0.0.1:%d/druid-e2e/%s:v1", registryPort, name)
	runtimeArtifact := fmt.Sprintf("%s:%d/druid-e2e/%s:v1", containerHost, registryPort, name)
	backupArtifact := fmt.Sprintf("%s:%d/druid-e2e/%s-backup:v1", containerHost, registryPort, name)
	e2e.RunEnv(t, []string{"DRUID_REGISTRY_PLAIN_HTTP=true", "HOME=" + bins.Home}, bins.Druid, "push", pushArtifact, fixture.Dir)

	socket := filepath.Join(os.TempDir(), fmt.Sprintf("druid-docker-volume-%d.sock", time.Now().UnixNano()))
	t.Cleanup(func() { _ = os.Remove(socket) })
	stateDir := filepath.Join(t.TempDir(), "state")
	logs := e2e.StartDaemon(t, bins, "docker", socket, stateDir, []string{
		"--docker-worker-image", workerImage,
		"--docker-volume-prefix", "druid-e2e",
		"--worker-callback-listen", fmt.Sprintf(":%d", callbackPort),
		"--worker-callback-url", fmt.Sprintf("http://%s:%d", containerHost, callbackPort),
		"--unsafe-allow-unauthenticated-management",
	}, []string{"DRUID_REGISTRY_PLAIN_HTTP=true"})
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("druid daemon logs:\n%s", logs.String())
		}
	})

	created := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket,
		"create",
		"-p", fmt.Sprintf("%d:http", fixture.RoutePort),
		runtimeArtifact,
		fixture.Name,
	)
	if created.Status != "created" {
		t.Fatalf("created status = %s, want created", created.Status)
	}
	if !strings.HasPrefix(created.Root, "docker-volume://druid-e2e-") {
		t.Fatalf("root = %s, want docker volume ref", created.Root)
	}
	started := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "start", created.ID)
	if started.Status != "running" {
		t.Fatalf("started status = %s, want running", started.Status)
	}
	body := e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/env.txt", fixture.RoutePort))
	env := e2e.ParseEnv(body)
	e2e.AssertRuntimeEnv(t, env, fixture, "docker", created.ID)

	// The standalone druid-dev server owns file watching; this lifecycle test
	// needs only the Scroll command that produces the backup fixture.
	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/commands/record?sync=true", "")

	volume := strings.TrimPrefix(created.Root, "docker-volume://")
	if got := readDockerRootFile(t, volume, "data/finite.txt"); !strings.Contains(got, "finite-ok") {
		t.Fatalf("finite file = %q, want finite-ok", got)
	}

	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/backup", fmt.Sprintf(`{"artifact":%q}`, backupArtifact))
	if got := e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/index.txt", fixture.RoutePort)); !strings.Contains(got, "healthy") {
		t.Fatalf("backup restart index = %q, want healthy", got)
	}
	writeDockerRootFile(t, volume, "data/public/index.txt", "mutated\n")
	if got := readDockerRootFile(t, volume, "data/public/index.txt"); !strings.Contains(got, "mutated") {
		t.Fatalf("mutated root index = %q, want mutated", got)
	}
	if got := e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/index.txt", fixture.RoutePort)); !strings.Contains(got, "mutated") {
		t.Fatalf("mutated index = %q, want mutated", got)
	}

	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/restore", fmt.Sprintf(`{"artifact":%q,"restart":true}`, backupArtifact))
	if got := e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/index.txt", fixture.RoutePort)); !strings.Contains(got, "healthy") {
		t.Fatalf("restored index = %q, want healthy", got)
	}
	e2e.UnixJSONRequest(t, socket, http.MethodDelete, "/api/v1/scrolls/"+created.ID+"?purge_data=true", "")
}

func TestDockerBackendColdstarterFrontsRuntime(t *testing.T) {
	e2e.RequireDocker(t)
	bins := e2e.BuildBinaries(t)
	image := e2e.BuildDockerImage(t, fmt.Sprintf("druid-coldstart-e2e:%d", time.Now().UnixNano()))
	t.Run("legacy", func(t *testing.T) { checkColdstarterHandoff(t, bins, image, false) })
	t.Run("ready-serving-procedure", func(t *testing.T) { checkColdstarterHandoff(t, bins, image, true) })
}
func checkColdstarterHandoff(t *testing.T, bins e2e.Binaries, image string, gated bool) {
	runtimePort := e2e.FreePort(t)
	publicPort := e2e.FreePort(t)
	callbackPort := e2e.FreePort(t)
	name := fmt.Sprintf("docker-coldstart-%d", time.Now().UnixNano())
	fixtureDir := writeColdstarterFixture(t, filepath.Join(t.TempDir(), "scroll"), name, image, runtimePort)
	wakeCommand := "start"
	if gated {
		wakeCommand = "wake"
		path := filepath.Join(fixtureDir, "scroll.yaml")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		manifest := strings.Replace(string(raw), "  start:\n    run: restart", "  wake:\n    run: always", 1)
		manifest = strings.Replace(manifest, "      - id: web\n", "  start:\n    run: persistent\n    needs: [wake]\n    procedures:\n      - id: web\n        readiness: {kind: http, port: http, path: /index.txt, periodSeconds: 1, timeoutSeconds: 1}\n", 1)
		if err := os.WriteFile(path, []byte(manifest), 0644); err != nil {
			t.Fatal(err)
		}
	}
	containerHost := e2e.DockerHostAddress(t)

	socket := filepath.Join(os.TempDir(), fmt.Sprintf("druid-coldstart-%d.sock", time.Now().UnixNano()))
	t.Cleanup(func() { _ = os.Remove(socket) })
	stateDir := filepath.Join(t.TempDir(), "state")
	logs := e2e.StartDaemon(t, bins, "docker", socket, stateDir, []string{
		"--docker-worker-image", image,
		"--docker-storage", "bind",
		"--docker-bind-root", filepath.Join(stateDir, "scrolls"),
		"--worker-callback-listen", fmt.Sprintf(":%d", callbackPort),
		"--worker-callback-url", fmt.Sprintf("http://%s:%d", containerHost, callbackPort),
		"--unsafe-allow-unauthenticated-management",
	}, nil)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("druid daemon logs:\n%s", logs.String())
		}
	})

	created := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "create", "-p", fmt.Sprintf("%d:http", publicPort), fixtureDir, name)
	if created.Status != "created" {
		t.Fatalf("created status = %s, want created", created.Status)
	}
	started := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "start", created.ID)
	if started.Status != "running" {
		t.Fatalf("started status = %s, want running", started.Status)
	}
	defer e2e.UnixJSONRequest(t, socket, http.MethodDelete, "/api/v1/scrolls/"+created.ID+"?purge_data=true", "")
	if gated {
		time.Sleep(3 * time.Second)
	} // No application probe may wake the dependency.
	queue := readProcedureStatusMap(t, socket, "/api/v1/scrolls/"+created.ID+"/queue")
	if queue[wakeCommand]["coldstart"].Status != "running" {
		t.Fatalf("queue = %#v, want start/coldstart running", queue)
	}
	if got := e2e.WaitHTTP(t, fmt.Sprintf("http://127.0.0.1:%d/index.txt", publicPort)); !strings.Contains(got, "cold-started") {
		t.Fatalf("served body = %q, want cold-started", got)
	}
}

type lockStatus struct {
	Status string `json:"status"`
}

func readProcedureStatusMap(t *testing.T, socket string, path string) map[string]map[string]lockStatus {
	t.Helper()
	body := e2e.UnixJSONRequest(t, socket, http.MethodGet, path, "")
	statuses := map[string]map[string]lockStatus{}
	if err := json.Unmarshal([]byte(body), &statuses); err != nil {
		t.Fatalf("decode %s JSON: %v\n%s", path, err, body)
	}
	return statuses
}

func assertPortBound(t *testing.T, statuses []e2e.RuntimePortStatus, fixture e2e.Fixture) {
	t.Helper()
	for _, status := range statuses {
		if status.Name == "http" && status.Procedure == fixture.ServeProc {
			if !status.Bound {
				t.Fatalf("port status = %#v, want bound", status)
			}
			if status.HostPort != fixture.RoutePort {
				t.Fatalf("host port = %d, want %d in status %#v", status.HostPort, fixture.RoutePort, status)
			}
			if status.Source != "docker-container-stats" {
				t.Fatalf("source = %s, want docker-container-stats in status %#v", status.Source, status)
			}
			if status.RXBytes == nil || status.TXBytes == nil || status.TrafficBytes == nil {
				t.Fatalf("traffic counters missing in status %#v", status)
			}
			if *status.TrafficBytes == 0 || status.TrafficOK == nil || !*status.TrafficOK {
				t.Fatalf("traffic status = %#v, want positive traffic and traffic_ok=true", status)
			}
			return
		}
	}
	t.Fatalf("http port for %s not found in %#v", fixture.ServeProc, statuses)
}

func writeColdstarterFixture(t *testing.T, dir string, name string, image string, port int) string {
	t.Helper()
	yaml := fmt.Sprintf(`name: %s
desc: Coldstarter integration fixture
version: 0.1.0
app_version: "test"
serve: start
ports:
  - name: http
    protocol: http
    port: %d
commands:
  start:
    run: restart
    procedures:
      - id: coldstart
        image: %s
        expectedPorts:
          - name: http
            keepAliveTraffic: 1b/5m
        mounts:
          - path: /runtime
            sub_path: .
        env:
          DRUID_ROOT: /runtime
          DRUID_PORT_HTTP_COLDSTARTER: generic
        command:
          - druid-coldstarter
      - id: web
        image: busybox:1.36
        expectedPorts:
          - name: http
            keepAliveTraffic: 1b/5m
        mounts:
          - path: /site
            sub_path: public
        command:
          - sh
          - -c
          - >-
            set -eu;
            mkdir -p /site;
            printf 'cold-started\n' > /site/index.txt;
            httpd -f -p %d -h /site
`, name, port, image, port)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scroll.yaml"), []byte(yaml), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readDockerRootFile(t *testing.T, root string, path string) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		out := e2e.Run(t, "docker", "run", "--rm", "-v", root+":/runtime:ro", "busybox:1.36", "sh", "-c", "cat /runtime/"+path+" 2>&1 || true")
		if !strings.Contains(out, "No such file") {
			return out
		}
		last = out
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("read docker root %s:%s: %s", root, path, last)
	return ""
}

func writeDockerRootFile(t *testing.T, root string, path string, body string) {
	t.Helper()
	directory := filepath.ToSlash(filepath.Dir(path))
	script := fmt.Sprintf("mkdir -p /runtime/%s && printf %%s %q > /runtime/%s", directory, body, path)
	e2e.Run(t, "docker", "run", "--rm", "-v", root+":/runtime", "busybox:1.36", "sh", "-c", script)
}

func waitDockerContainersGone(t *testing.T, labels ...string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		for _, label := range labels {
			out := e2e.Run(t, "docker", "ps", "-a", "--filter", "label=druid.command="+label, "--format", "{{.Names}}")
			if strings.TrimSpace(out) != "" {
				found = true
			}
		}
		if !found {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("docker containers still exist for labels %v", labels)
}

func TestDockerRunsOneReplica(t *testing.T) {
	e2e.RequireDocker(t)
	backend, err := dockerruntime.New(ports.ProcedureStatusObserverFunc(func(ports.ProcedureStatusUpdate) {}))
	if err != nil {
		t.Fatal(err)
	}
	logs := logger.SetupLogsCapture()
	for _, tc := range []struct {
		count    int32
		warnings int
	}{{0, 1}, {1, 0}, {3, 1}} {
		t.Run(fmt.Sprint(tc.count), func(t *testing.T) {
			id := fmt.Sprintf("replicas-%d", time.Now().UnixNano())
			root := backend.RootRef(id, "")
			t.Cleanup(func() {
				if err := backend.StopRuntime(root); err != nil {
					t.Error(err)
				}
			})
			_, err := backend.RunCommand(ports.RuntimeCommand{
				ScrollID: id, Root: root, Name: id,
				Command: &domain.CommandInstructionSet{Run: domain.RunModePersistent, Procedures: []*domain.Procedure{
					{Image: "busybox:1.36", Command: []string{"sleep", "300"}, Replicas: &tc.count},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			running := e2e.Run(t, "docker", "ps", "-q", "--filter", "label=druid.command="+id)
			if got := len(strings.Fields(running)); got != 1 {
				t.Errorf("running containers = %d, want 1", got)
			}
			warnings := logs.FilterLevelExact(zap.WarnLevel).FilterField(zap.String("scroll_id", id))
			if warnings.Len() != tc.warnings || warnings.FilterField(zap.Int32("requested_replicas", tc.count)).Len() != tc.warnings {
				t.Errorf("unexpected warnings for %d replicas: %v", tc.count, warnings.All())
			}
		})
	}
}
