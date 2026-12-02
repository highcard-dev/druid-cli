package cli

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretsReplaceSendsStdinOnDaemonSocket(t *testing.T) {
	dir, err := os.MkdirTemp(os.TempDir(), "dru-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "dr.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"PASSWORD":"private-value","EMPTY":""}`
	bodyReceived := make(chan string, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/api/v1/scrolls/example/secrets" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		bodyReceived <- string(body)
		w.WriteHeader(http.StatusNoContent)
	})}
	go server.Serve(listener)
	defer server.Close()
	oldSocket, oldURL := daemonSocket, daemonURL
	t.Cleanup(func() { daemonSocket, daemonURL = oldSocket, oldURL })
	daemonSocket, daemonURL = socket, ""
	cmd, _, err := RootCmd.Find([]string{"secrets", "replace"})
	if err != nil || cmd.Name() != "replace" {
		t.Fatal("secrets replace command missing")
	}
	previous := cmd.Context()
	cmd.SetContext(t.Context())
	defer cmd.SetContext(previous)
	cmd.SetIn(strings.NewReader(payload))
	defer cmd.SetIn(nil)
	if err := cmd.RunE(cmd, []string{"example"}); err != nil {
		t.Fatal(err)
	}
	if <-bodyReceived != payload {
		t.Fatal("CLI changed the JSON supplied on stdin")
	}
	t.Run("TCP management target", func(t *testing.T) {
		remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("secret request reached TCP server")
			w.WriteHeader(http.StatusForbidden)
		}))
		defer remote.Close()
		daemonURL = remote.URL
		cmd.SetIn(strings.NewReader(payload))
		if err := cmd.RunE(cmd, []string{"example"}); err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatal("expected a redacted error for a TCP management target")
		}
	})
}
