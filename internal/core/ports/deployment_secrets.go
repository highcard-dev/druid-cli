package ports

import (
	"context"
	"errors"

	"github.com/highcard-dev/daemon/internal/core/domain"
)

type DeploymentSecretBackend interface {
	DeploymentSecretKeys(context.Context, *domain.RuntimeScroll) ([]string, error)
	ReplaceDeploymentSecrets(context.Context, *domain.RuntimeScroll, map[string]string) error
}

var ErrInvalidDeploymentSecrets = errors.New("invalid deployment secret overrides")
var ErrDeploymentSecretsForbidden = errors.New("deployment secrets require the runtime owner")
