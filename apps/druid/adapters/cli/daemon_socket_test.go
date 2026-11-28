package cli

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func managementSocketTestPath(t *testing.T) string {
	t.Helper()
	// Some platforms limit Unix socket paths to roughly 100 bytes.
	dir, err := os.MkdirTemp("", "dru-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "runtime.sock")
}

func TestManagementSocketIsOwnerOnly(t *testing.T) {
	path := managementSocketTestPath(t)
	listener, err := openManagementSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("socket permissions = %o, want 0600", info.Mode().Perm())
	}
	if other, err := openManagementSocket(path); err == nil {
		other.Close()
		t.Fatal("replaced an active listener")
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestManagementSocketPreservesExistingFile(t *testing.T) {
	path := managementSocketTestPath(t)
	if err := os.WriteFile(path, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	if listener, err := openManagementSocket(path); err == nil {
		listener.Close()
		t.Fatal("replaced an existing file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "occupied" {
		t.Fatalf("existing file changed: %v", err)
	}
}

func TestManagementSocketRecoversAfterUncleanShutdown(t *testing.T) {
	path := managementSocketTestPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	listener, err := openManagementSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
}
