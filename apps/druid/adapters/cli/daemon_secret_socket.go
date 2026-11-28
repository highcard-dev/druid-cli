package cli

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/highcard-dev/daemon/internal/utils"
)

// Value-bearing requests never pass through the management TCP listener, even
// when local development explicitly enables unauthenticated management.
func openSecretSyncSocket(stateDir string) (net.Listener, error) {
	path := utils.DockerSecretSyncSocketPath(stateDir)
	private := filepath.Dir(path)
	if err := utils.EnsurePrivateDir(private); err != nil {
		return nil, err
	}
	if existing, err := os.Lstat(path); err == nil {
		if existing.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("secret sync socket path is occupied")
		}
		conn, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			conn.Close()
			return nil, errors.New("secret sync socket is already active")
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, dialErr
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}
