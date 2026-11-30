package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// WritePrivateService creates two sibling commands sharing only a private HTTP listener.
// The consumer compares the DNS name with the one recorded on the previous start.
func WritePrivateService(t *testing.T, dir, name string) {
	t.Helper()
	manifest := fmt.Sprintf(`name: %s
desc: Private service discovery fixture
version: 1.0.0
app_version: "1"
serve: serve
ports:
  - {name: webdav, protocol: http, port: 8084, visibility: private}
  - {name: vscode, protocol: http, port: 3333, visibility: private}
  - {name: ssh, protocol: tcp, port: 2222, visibility: private}
  - {name: openhands, protocol: http, port: 8000, visibility: private}
  - {name: status, protocol: http, port: 4181, visibility: private}
commands:
  serve:
    run: persistent
    procedures:
      - image: busybox:1.36
        expectedPorts: [{name: status}]
        command: [sh, -ec, 'echo sibling-ok > /tmp/index.html; exec httpd -f -p 4181 -h /tmp']
  check:
    run: always
    procedures:
      - image: busybox:1.36
        mounts: [{path: /state}]
        command:
          - sh
          - -ec
          - >-
            test -n "$(printenv DRUID_PORT_STATUS_INTERNAL_HOST)" && test "$(printenv DRUID_PORT_STATUS)" = 4181;
            test -z "$(printenv DRUID_PORT_STATUS_HOST)" && test -z "$(printenv DRUID_PORT_STATUS_PUBLIC)";
            if test -e /state/dns-name; then test "$(cat /state/dns-name)" = "$(printenv DRUID_PORT_STATUS_INTERNAL_HOST)"; fi;
            printenv DRUID_PORT_STATUS_INTERNAL_HOST > /state/dns-name;
            for i in $(seq 1 45); do
                if wget -qO - -T 1 "http://$(printenv DRUID_PORT_STATUS_INTERNAL_HOST):$(printenv DRUID_PORT_STATUS)" | grep -qx sibling-ok; then exit 0; fi;
                sleep 1;
            done;
            exit 1
`, name)
	// Scrolls expand host environment references while loading their manifests.
	// Read the container env with printenv to preserve the lookup until execution.
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scroll.yaml"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
}

func CheckPrivateService(t *testing.T, bins Binaries, socket, artifact, name string, inspect func(RuntimeScroll)) {
	t.Helper()
	created := RunClientJSON[RuntimeScroll](t, bins, socket, "create", artifact, name)
	t.Cleanup(func() { RunClient(t, bins, socket, "delete", created.ID) })
	path := "/api/v1/scrolls/" + created.ID
	targets := RunClientJSON[[]RuntimeRoutingTarget](t, bins, socket, "routing", "targets", created.ID)
	if len(targets) != 0 {
		t.Fatalf("private-only Scroll advertised public targets: %#v", targets)
	}
	UnixJSONRequest(t, socket, http.MethodPost, path+"/routing", `{"assignments":[{"name":"status","port_name":"status","public_port":24181}]}`, http.StatusBadRequest)
	for i := 0; i < 2; i++ {
		started := RunClientJSON[RuntimeScroll](t, bins, socket, "start", created.ID)
		if started.Status != "running" {
			t.Fatalf("private-only start: %s", started.Status)
		}
		UnixJSONRequest(t, socket, http.MethodPost, path+"/commands/check?sync=true", "")
		inspect(created)
		RunClient(t, bins, socket, "stop", created.ID)
	}
}
