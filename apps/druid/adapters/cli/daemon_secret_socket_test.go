package cli

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/highcard-dev/daemon/internal/utils"
)

func TestPrivateSecretSocket(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(dir, strings.Repeat("a", 110)))
	state := filepath.Join(dir, strings.Repeat("s", 110))
	path := utils.DockerSecretSyncSocketPath(state)
	t.Cleanup(func() { os.Remove(filepath.Dir(path)) })
	listener, err := openSecretSyncSocket(state)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("socket must have owner-only permissions")
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if _, err := openSecretSyncSocket(state); err == nil {
		t.Fatal("replaced an active listener")
	}
	listener.Close()
	if err := os.Chmod(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := openSecretSyncSocket(state); err == nil {
		t.Fatal("accepted an accessible socket directory")
	}
}
