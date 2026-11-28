package daemonclient

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSecretSocketRefusesMismatchedPeerBeforeSending(t *testing.T) {
	dir, err := os.MkdirTemp(os.TempDir(), "dru-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "test.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	conn, err := dialSecretSocket(t.Context(), path, os.Geteuid()+1)
	if err == nil {
		conn.Close()
		t.Fatal("accepted a different UID")
	}
	server, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.SetReadDeadline(time.Now().Add(time.Second))
	var buf [1]byte
	if n, err := server.Read(buf[:]); n != 0 || err != io.EOF {
		t.Fatal("untrusted peer should see a closed connection with no bytes")
	}
}
