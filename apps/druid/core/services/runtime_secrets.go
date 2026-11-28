package services

import (
	"context"
	"strings"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

func (s *RuntimeSupervisor) SyncDeploymentSecrets(ctx context.Context, id string, binding domain.DeploymentSecretBinding, overrides map[string]string) error {
	if binding.DeploymentUID == "" || binding.Generation < 0 || (binding.SourceName != "") == (overrides != nil) {
		return ports.ErrInvalidSecretSync
	}
	size := 0
	for key, value := range overrides {
		if !domain.ValidSecretKey(key) || strings.ContainsRune(value, 0) {
			return ports.ErrInvalidSecretSync
		}
		size += len(key) + len(value)
	}
	if size > 1<<20 {
		return ports.ErrInvalidSecretSync
	}
	unlock := s.lockRuntimeOperation(id)
	defer unlock()
	impl, ok := s.runtimeBackend.(ports.DeploymentSecretBackend)
	if !ok {
		return ports.ErrInvalidSecretSync
	}
	// An inactive deployment need not start a session to stage new settings.
	s.mu.Lock()
	session := s.sessions[id]
	s.mu.Unlock()
	var current *domain.RuntimeScroll
	if session != nil {
		session.mu.Lock()
		defer session.mu.Unlock()
		current = session.runtimeScroll
	} else {
		var err error
		current, err = s.store.GetScroll(id)
		if err != nil {
			return err
		}
	}
	old := current.Secrets.Binding
	if old != nil && (old.DeploymentUID != binding.DeploymentUID || old.SourceName != binding.SourceName || old.Generation > binding.Generation) {
		return ports.ErrSecretConflict
	}
	if err := impl.SyncDeploymentSecrets(ctx, current, binding, overrides); err != nil {
		return err
	}
	if old != nil && *old == binding {
		return nil
	}
	next := *current
	next.Secrets.Binding = &binding
	if err := s.store.UpdateScroll(&next); err != nil {
		return err
	}
	if session != nil {
		session.runtimeScroll.Secrets.Binding = &binding
	}
	return nil
}

func reconcileSecretManifest(backend ports.RuntimeBackendInterface, scroll *domain.RuntimeScroll) error {
	if scroll.Secrets.Binding != nil {
		if projector, ok := backend.(ports.DeploymentSecretProjector); ok {
			return projector.ReconcileDeploymentSecretManifest(context.Background(), scroll)
		}
	}
	return nil
}
