package ports

import (
	"context"
	"errors"

	"github.com/highcard-dev/daemon/internal/core/domain"
)

// DeploymentSecretBackend is the runtime management capability. Callers supply
// a canonical Secret binding for Kubernetes, or an entire private map for Docker.
type DeploymentSecretBackend interface {
	SyncDeploymentSecrets(ctx context.Context, scroll *domain.RuntimeScroll, binding domain.DeploymentSecretBinding, overrides map[string]string) error
}

// DeploymentSecretProjector reconciles release-specific Kubernetes projections
// when installing or restoring a manifest on an already bound deployment.
type DeploymentSecretProjector interface {
	ReconcileDeploymentSecretManifest(context.Context, *domain.RuntimeScroll) error
}

var ErrSecretConflict = errors.New("deployment secret binding or generation conflict")
var ErrInvalidSecretSync = errors.New("invalid deployment secret synchronization request")
