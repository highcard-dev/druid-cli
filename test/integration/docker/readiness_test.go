//go:build integration && docker

package docker_test

import (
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

func TestReadinessControlsNewConnections(t *testing.T) {
	e2e.RequireDocker(t)
	bins := e2e.BuildBinaries(t)
	name := fmt.Sprintf("ready-%d", time.Now().UnixNano())
	port, publicPort, callback := e2e.FreePort(t), e2e.FreePort(t), e2e.FreePort(t)
	f := e2e.WriteFixture(t, filepath.Join(t.TempDir(), "scroll"), name, port, publicPort)
	manifest := filepath.Join(f.Dir, "scroll.yaml")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Replace(string(raw), "        expectedPorts:", "        readiness: {kind: http, port: http, path: /health, periodSeconds: 1, timeoutSeconds: 1, failureThreshold: 1}\n        expectedPorts:", 1)
	extraPort := e2e.FreePort(t)
	content = strings.Replace(content, "commands:\n", fmt.Sprintf("  - {name: upstream, port: %d, protocol: http, visibility: private}\ncommands:\n  upstream:\n    run: persistent\n    procedures:\n      - id: db-%s\n        image: busybox:1.36\n        expectedPorts: [{name: upstream}, {name: http}]\n        command: [sh, -ec, 'echo peer > /tmp/check; exec httpd -f -h /tmp -p %d']\n", extraPort, name, extraPort), 1)
	if err := os.WriteFile(manifest, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	img := e2e.BuildDockerImage(t, "druid-cli-e2e:"+name)
	state := t.TempDir()
	socket := filepath.Join(os.TempDir(), name+".sock")
	t.Cleanup(func() { os.Remove(socket) })
	logs := e2e.StartDaemon(t, bins, "docker", socket, state, []string{"--docker-worker-image", img, "--docker-storage", "bind", "--docker-bind-root", filepath.Join(state, "scrolls"), "--worker-callback-listen", fmt.Sprintf(":%d", callback), "--worker-callback-url", fmt.Sprintf("http://%s:%d", e2e.DockerHostAddress(t), callback), "--unsafe-allow-unauthenticated-management"}, nil)
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	created := e2e.RunClientJSON[e2e.RuntimeScroll](t, bins, socket, "create", "-p", fmt.Sprintf("%d:http", publicPort), f.Dir, name)
	defer e2e.UnixJSONRequest(t, socket, "DELETE", "/api/v1/scrolls/"+created.ID+"?purge_data=true", "")
	e2e.RunClient(t, bins, socket, "start", created.ID)
	e2e.UnixJSONRequest(t, socket, http.MethodPost, "/api/v1/scrolls/"+created.ID+"/commands/upstream?sync=true", "")
	wait := func(want bool, test func() bool) {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			if test() == want {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("route did not converge to reachable=%v", want)
	}
	var worker string
	wait(true, func() bool {
		worker = strings.TrimSpace(e2e.Run(t, "docker", "ps", "-q", "--filter", "label=druid.procedure="+f.ServeProc))
		return worker != ""
	})
	public := func() bool {
		c := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/index.txt", publicPort))
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200
	}
	rootHash := strings.TrimSpace(e2e.Run(t, "docker", "inspect", "-f", `{{index .Config.Labels "druid.root-hash"}}`, worker))
	var frontend string
	wait(true, func() bool {
		frontend = strings.TrimSpace(e2e.Run(t, "docker", "ps", "-q", "--filter", "label=druid.role=readiness-frontend", "--filter", "label=druid.root-hash="+rootHash))
		return frontend != ""
	})
	peer := strings.TrimSpace(e2e.Run(t, "docker", "ps", "-q", "--filter", "label=druid.procedure=db-"+name))
	// The unrelated command also declared the gated port. It still starts and
	// serves its own private port, but must never publish the gated host port.
	if got := e2e.Run(t, "docker", "inspect", "-f", `{{len .HostConfig.PortBindings}}`, peer); strings.TrimSpace(got) != "0" {
		t.Fatalf("unprobed peer published a gated port: %s", got)
	}

	bridge := "druid-net-" + rootHash
	aliases := strings.Fields(e2e.Run(t, "docker", "inspect", "-f", fmt.Sprintf(`{{range (index .NetworkSettings.Networks %q).Aliases}}{{.}} {{end}}`, bridge), frontend))
	alias := ""
	for _, a := range aliases {
		if strings.HasPrefix(a, "druid-port-") {
			alias = a
			break
		}
	}
	if alias == "" {
		t.Fatal("frontend has no stable alias")
	}
	if got := e2e.Run(t, "docker", "inspect", "-f", `{{len .HostConfig.PortBindings}}/{{len .NetworkSettings.Networks}}`, worker); strings.TrimSpace(got) != "0/1" {
		t.Fatalf("worker exposure: %s", got)
	}
	client := strings.TrimSpace(e2e.Run(t, "docker", "run", "-d", "--network", bridge, "busybox:1.36", "sleep", "300"))
	defer e2e.Run(t, "docker", "rm", "-f", client)
	private := func() bool {
		return exec.Command("docker", "exec", client, "wget", "-T", "1", "-qO-", "http://"+alias+fmt.Sprintf(":%d/index.txt", port)).Run() == nil
	}
	peerName := strings.TrimSpace(e2e.Run(t, "docker", "exec", worker, "printenv", "DRUID_PORT_UPSTREAM_INTERNAL_HOST"))
	peerNumber := strings.TrimSpace(e2e.Run(t, "docker", "exec", worker, "printenv", "DRUID_PORT_UPSTREAM"))
	peerURL := "http://" + peerName + ":" + peerNumber + "/check"
	wait(true, func() bool {
		out, err := exec.Command("docker", "exec", worker, "wget", "-T", "2", "-qO-", peerURL).Output()
		return err == nil && strings.TrimSpace(string(out)) == "peer"
	})
	physicalIP := strings.TrimSpace(e2e.Run(t, "docker", "inspect", "-f", `{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}`, worker))
	if exec.Command("docker", "exec", client, "wget", "-T", "2", "-qO-", fmt.Sprintf("http://%s:%d/index.txt", physicalIP, port)).Run() == nil {
		t.Fatal("client bypassed the frontend")
	}
	wait(false, public)
	wait(false, private)
	for _, up := range []bool{true, false, true} {
		if up {
			e2e.Run(t, "docker", "exec", worker, "touch", "/site/health")
		} else {
			e2e.Run(t, "docker", "exec", worker, "rm", "/site/health")
		}
		wait(up, public)
		wait(up, private)
	}
	// A restarted frontend has no stored readiness decision; the daemon restores membership.
	e2e.Run(t, "docker", "restart", frontend)
	wait(true, public)
	resp := e2e.UnixJSONRequest(t, socket, "GET", "/api/v1/scrolls/"+created.ID+"/ports", "")
	if !strings.Contains(resp, `"state":"ready"`) {
		t.Fatalf("readiness missing: %s", resp)
	}
}
