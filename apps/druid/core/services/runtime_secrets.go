package services

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

func (s *RuntimeSupervisor) ReplaceDeploymentSecrets(ctx context.Context, id string, overrides map[string]string) error {
	return s.replaceDeploymentSecrets(ctx, id, "", overrides)
}

func (s *RuntimeSupervisor) ReplaceOwnedDeploymentSecrets(ctx context.Context, id, subject string, overrides map[string]string) error {
	if subject == "" {
		return ports.ErrDeploymentSecretsForbidden
	}
	return s.replaceDeploymentSecrets(ctx, id, subject, overrides)
}

func (s *RuntimeSupervisor) replaceDeploymentSecrets(ctx context.Context, id, subject string, overrides map[string]string) error {
	unlock := s.lockRuntimeOperation(id)
	defer unlock()
	scroll, err := s.store.GetScroll(id)
	if err != nil {
		return err
	}
	if subject != "" && scroll.OwnerID != subject {
		return ports.ErrDeploymentSecretsForbidden
	}
	if overrides == nil {
		return ports.ErrInvalidDeploymentSecrets
	}
	size := 0
	for key, value := range overrides {
		size += len(key) + len(value)
		if !domain.ValidSecretKey(key) || !utf8.ValidString(value) || strings.ContainsRune(value, 0) || size > 1<<20 {
			return ports.ErrInvalidDeploymentSecrets
		}
	}
	backend, ok := s.runtimeBackend.(ports.DeploymentSecretBackend)
	if !ok {
		return ports.ErrInvalidDeploymentSecrets
	}
	return backend.ReplaceDeploymentSecrets(ctx, scroll, overrides)
}

func (s *RuntimeSupervisor) OwnedDeploymentSecretMetadata(ctx context.Context, id, subject string) (domain.DeploymentSecretMetadata, error) {
	var metadata domain.DeploymentSecretMetadata
	unlock := s.lockRuntimeOperation(id)
	defer unlock()
	scroll, err := s.store.GetScroll(id)
	if err != nil {
		return metadata, err
	}
	if subject == "" || scroll.OwnerID != subject {
		return metadata, ports.ErrDeploymentSecretsForbidden
	}
	backend, ok := s.runtimeBackend.(ports.DeploymentSecretBackend)
	if !ok {
		return metadata, ports.ErrInvalidDeploymentSecrets
	}
	keys, err := backend.DeploymentSecretKeys(ctx, scroll)
	if err != nil {
		return metadata, err
	}
	slices.Sort(keys)
	metadata.Keys = append([]string{}, keys...)
	metadata.Declarations = append([]domain.SecretDeclaration{}, scroll.Secrets.Declarations...)
	return metadata, nil
}
