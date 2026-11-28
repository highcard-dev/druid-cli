package docker

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

func TestDockerDeploymentSecrets(t *testing.T) {
	backend := Backend{config: Config{StateDir: t.TempDir()}}
	scroll := &domain.RuntimeScroll{ID: "one", Root: "docker-volume://one"}
	fallback := "default"
	cmd := ports.RuntimeCommand{Root: scroll.Root, Secrets: domain.RuntimeSecretState{
		Declarations: []domain.SecretDeclaration{{Name: "AUTH", Default: &fallback}},
	}}
	path, err := backend.secretPath(scroll.Root)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want map[string]string) {
		t.Helper()
		fresh := Backend{config: backend.config}
		got, err := fresh.secretsForProcedure(cmd)
		if err != nil || !maps.Equal(got, want) {
			t.Fatalf("resolved overrides differ from expected; error = %v", err)
		}
	}
	checkKeys := func(want ...string) {
		t.Helper()
		keys, err := backend.DeploymentSecretKeys(t.Context(), scroll)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(keys)
		if keys == nil || !slices.Equal(keys, want) {
			t.Fatal("unexpected override key names")
		}
	}
	replace := func(values map[string]string) {
		t.Helper()
		if err := backend.ReplaceDeploymentSecrets(t.Context(), scroll, values); err != nil {
			t.Fatal(err)
		}
	}

	checkKeys()
	check(map[string]string{"AUTH": fallback})
	replace(map[string]string{"AUTH": "override", "OTHER": "ignored"})
	checkKeys("AUTH", "OTHER")
	check(map[string]string{"AUTH": "override"})
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("snapshot must have mode 0600")
	}
	replace(map[string]string{"AUTH": ""})
	checkKeys("AUTH")
	check(map[string]string{"AUTH": ""})
	replace(map[string]string{})
	checkKeys()
	check(map[string]string{"AUTH": fallback})
	cmd.Secrets.Declarations = append(cmd.Secrets.Declarations, domain.SecretDeclaration{Name: "REQUIRED"})
	if _, err := backend.secretsForProcedure(cmd); err == nil || !strings.Contains(err.Error(), "REQUIRED") {
		t.Fatal("expected missing required key")
	}
	if err := backend.removeDeploymentSecrets(scroll.Root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("snapshot not removed")
	}
}
