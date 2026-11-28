package docker

import (
	"errors"
	"os"
	"testing"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

func TestDockerSecretSnapshotsPersistAndEnforceBinding(t *testing.T) {
	b := Backend{config: Config{StateDir: t.TempDir()}}
	binding := domain.DeploymentSecretBinding{DeploymentUID: "owner-a", Generation: 1}
	scroll := &domain.RuntimeScroll{ID: "same", Root: "docker-volume://one"}
	sync := func(values map[string]string) error {
		return b.SyncDeploymentSecrets(t.Context(), scroll, binding, values)
	}
	if err := sync(map[string]string{"AUTH": "demo", "EXTRA": "ignore"}); err != nil {
		t.Fatal(err)
	}
	binding.Generation = 2
	if err := sync(map[string]string{"AUTH": ""}); err != nil {
		t.Fatal(err)
	}
	if err := sync(map[string]string{"AUTH": "different"}); !errors.Is(err, ports.ErrSecretConflict) {
		t.Fatal("accepted conflicting snapshot")
	}
	path, _ := b.secretPath(scroll.Root)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private mode mismatch")
	}
	fresh := Backend{config: b.config}
	cmd := ports.RuntimeCommand{Root: scroll.Root, Secrets: domain.RuntimeSecretState{Binding: &binding, Declarations: []domain.SecretDeclaration{{Name: "AUTH"}}}}
	values, err := fresh.secretsForProcedure(cmd)
	if err != nil || len(values) != 1 || values["AUTH"] != "" {
		t.Fatal("reloaded snapshot mismatch")
	}
	binding.Generation = 1
	if err := sync(map[string]string{}); !errors.Is(err, ports.ErrSecretConflict) {
		t.Fatal("accepted stale snapshot")
	}
	binding.DeploymentUID = "owner-b"
	if _, err = fresh.secretsForProcedure(cmd); !errors.Is(err, ports.ErrSecretConflict) {
		t.Fatal("accepted foreign snapshot")
	}
	if err := b.removeDeploymentSecrets(scroll.Root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("snapshot not removed")
	}
}
