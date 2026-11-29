package services

import (
	"testing"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

func TestSecretInheritanceUsesPersistedManifestProvenance(t *testing.T) {
	var received ports.RuntimeCommand
	backend := &fakeWorkerBackend{runCommand: func(c ports.RuntimeCommand) (*int, error) { received = c; return nil, nil }}
	session := newRuntimeSessionExecutionTest(t, executionScrollYAML()+"\nsecrets: [{name: KEY, default: public}]\n", backend)
	session.runtimeScroll.Secrets.AcceptManifest(session.scrollService.GetFile())
	if err := session.runCommand("serve"); err != nil || len(received.Secrets.Declarations) != 1 {
		t.Fatalf("trusted command missing declarations: %v", err)
	}
	if err := session.runCommand("serve", map[string]map[string]string{"web": {"KEY": "override"}}); err == nil {
		t.Fatal("accepted override collision")
	}
	if err := session.AddCommand("serve", &domain.CommandInstructionSet{Procedures: []*domain.Procedure{{Image: "busybox"}}}); err != nil {
		t.Fatal(err)
	}
	stored, err := session.store.GetScroll(session.runtimeScroll.ID)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := NewRuntimeSession(session.store, stored, backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.runCommand("serve"); err != nil || len(received.Secrets.Declarations) != 0 {
		t.Fatalf("shadow command inherited declarations: %v", err)
	}
}
