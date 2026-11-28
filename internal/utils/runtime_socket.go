package utils

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func DefaultRuntimeSocketPath() string {
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		return filepath.Join(runtimeDir, "druid", "runtime.sock")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("druid-%d-runtime.sock", os.Getuid()))
}

func DefaultRuntimeStateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".druid", "runtime"), nil
}

// EnsurePrivateDir refuses existing symlinks, shared directories, and
// directories pre-created by another user under a shared temporary root.
func EnsurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(owner.Uid) != os.Getuid() || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("private directory must be owned by the daemon user and have mode 0700")
	}
	return nil
}
