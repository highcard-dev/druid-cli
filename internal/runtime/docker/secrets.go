package docker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	"github.com/highcard-dev/daemon/internal/utils"
)

type secretSnapshot struct {
	Binding   domain.DeploymentSecretBinding `json:"binding"`
	Overrides map[string]string              `json:"overrides"`
}

func (b *Backend) secretPath(root string) (string, error) {
	if b.config.StateDir == "" {
		return "", errors.New("private deployment secret store is not configured")
	}
	digest := sha256.Sum256([]byte(root))
	return filepath.Join(b.config.StateDir, "private", "deployment-secrets", fmt.Sprintf("%x.json", digest)), nil
}

func readSecretSnapshot(path string) (*secretSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snapshot secretSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Overrides == nil {
		return nil, errors.New("invalid private deployment secret snapshot")
	}
	return &snapshot, nil
}

func (b *Backend) SyncDeploymentSecrets(_ context.Context, scroll *domain.RuntimeScroll, binding domain.DeploymentSecretBinding, overrides map[string]string) error {
	if overrides == nil || binding.SourceName != "" {
		return ports.ErrInvalidSecretSync
	}
	path, err := b.secretPath(scroll.Root)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	for _, private := range []string{filepath.Dir(dir), dir} {
		if err := utils.EnsurePrivateDir(private); err != nil {
			return err
		}
	}
	old, err := readSecretSnapshot(path)
	if err == nil {
		if old.Binding.DeploymentUID != binding.DeploymentUID || old.Binding.Generation > binding.Generation {
			return ports.ErrSecretConflict
		}
		if old.Binding.Generation == binding.Generation {
			if !maps.Equal(old.Overrides, overrides) {
				return ports.ErrSecretConflict
			}
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(secretSnapshot{Binding: binding, Overrides: overrides}); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func (b *Backend) secretsForProcedure(command ports.RuntimeCommand) (map[string]string, error) {
	if len(command.Secrets.Declarations) == 0 {
		return nil, nil
	}
	binding := command.Secrets.Binding
	if binding == nil {
		return nil, errors.New("deployment secrets are not synchronized")
	}
	path, err := b.secretPath(command.Root)
	if err != nil {
		return nil, err
	}
	snapshot, err := readSecretSnapshot(path)
	if err != nil {
		return nil, fmt.Errorf("read deployment secret snapshot: %w", err)
	}
	if snapshot.Binding.DeploymentUID != binding.DeploymentUID || snapshot.Binding.Generation < binding.Generation {
		return nil, ports.ErrSecretConflict
	}
	resolved, missing := domain.ResolveDeploymentSecrets(command.Secrets.Declarations, snapshot.Overrides)
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing deployment secrets: %s", strings.Join(missing, ", "))
	}
	return resolved, nil
}

func (b *Backend) removeDeploymentSecrets(root string) error {
	if b.config.StateDir == "" {
		return nil
	}
	path, err := b.secretPath(root)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
