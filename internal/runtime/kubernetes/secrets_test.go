package kubernetes

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestRuntimeOwnsOverrideSecret(t *testing.T) {
	ctx := t.Context()
	const id, ns = "tenant", "games"
	pvc := pvcSpec(ns, dataPVCName(id), "", "1Gi")
	pvc.UID = "pvc-uid"
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: id + "-user-defined", Namespace: ns}, Data: map[string][]byte{"UNRELATED": []byte("keep")}}
	client := fake.NewSimpleClientset(pvc, foreign)
	b := NewWithClient(Config{Namespace: ns}, client)
	scroll := &domain.RuntimeScroll{ID: id, Root: ref(ns, pvc.Name)}
	fallback := "public$(literal)"
	cmd := ports.RuntimeCommand{
		Root: scroll.Root, ScrollID: id, Name: "serve",
		Secrets: domain.RuntimeSecretState{Declarations: []domain.SecretDeclaration{{Name: "PASSWORD", Default: &fallback}}},
		Command: &domain.CommandInstructionSet{Procedures: []*domain.Procedure{{Image: "init"}, {Image: "server"}}},
	}
	containers := func() []corev1.Container {
		t.Helper()
		prepared, err := b.prepareDeploymentSecrets(ctx, cmd)
		if err != nil {
			t.Fatal(err)
		}
		sts, err := persistentStatefulSetSpec(ns, cmd.Root, cmd.Name, "test", prepared.Command, prepared.ProcedureEnv, "")
		if err != nil {
			t.Fatal(err)
		}
		return append(sts.Spec.Template.Spec.InitContainers, sts.Spec.Template.Spec.Containers...)
	}
	checkDefault := func() {
		t.Helper()
		for _, c := range containers() {
			if len(c.Env) != 1 || c.Env[0].Name != "PASSWORD" || c.Env[0].Value != "public$$(literal)" || c.Env[0].ValueFrom != nil {
				t.Fatal("missing literal manifest default")
			}
		}
	}
	checkDefault()
	objects, err := client.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(objects.Items) != 1 {
		t.Fatal("default-only launch created an override Secret")
	}
	if keys, err := b.DeploymentSecretKeys(ctx, scroll); err != nil || len(keys) != 0 {
		t.Fatalf("unconfigured keys = %v, err = %v", keys, err)
	}

	for _, value := range []string{"sentinel-test-only", ""} {
		if err := b.ReplaceDeploymentSecrets(ctx, scroll, map[string]string{"PASSWORD": value, "UNUSED": "private"}); err != nil {
			t.Fatal(err)
		}
		keys, err := b.DeploymentSecretKeys(ctx, scroll)
		slices.Sort(keys)
		if err != nil || !slices.Equal(keys, []string{"PASSWORD", "UNUSED"}) {
			t.Fatalf("override keys = %v, err = %v", keys, err)
		}
		cs := containers()
		for _, c := range cs {
			if len(c.Env) != 1 || c.Env[0].Name != "PASSWORD" || c.Env[0].ValueFrom == nil || c.Env[0].ValueFrom.SecretKeyRef == nil {
				t.Fatal("missing declared secret key reference")
			}
			ref := c.Env[0].ValueFrom.SecretKeyRef
			if ref.Name != runtimeSecretPrefix+string(pvc.UID) || ref.Key != "PASSWORD" || ref.Optional != nil {
				t.Fatal("incorrect secret key reference")
			}
		}
		encoded, err := json.Marshal(cs)
		if err != nil || strings.Contains(string(encoded), "sentinel-test-only") {
			t.Fatal("override leaked into workload specification")
		}
		secret, _, err := b.deploymentSecret(ctx, cmd.Root)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := secret.Data["PASSWORD"]; !ok || string(got) != value || !metav1.IsControlledBy(secret, pvc) {
			t.Fatal("incorrect stored overrides or owner")
		}
	}
	if err := b.ReplaceDeploymentSecrets(ctx, scroll, map[string]string{"INVALID-KEY": "x"}); !errors.Is(err, ports.ErrInvalidDeploymentSecrets) {
		t.Fatal("invalid replacement accepted")
	}
	if err := b.ReplaceDeploymentSecrets(ctx, scroll, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	checkDefault()
	cmd.Secrets.Declarations = []domain.SecretDeclaration{{Name: "MISSING"}}
	if _, err := b.prepareDeploymentSecrets(ctx, cmd); err == nil || !strings.Contains(err.Error(), "MISSING") {
		t.Fatal("accepted missing required declaration")
	}
	if err := b.DeleteRuntime(scroll.Root, false); err != nil {
		t.Fatal(err)
	}
	_, err = client.CoreV1().Secrets(ns).Get(ctx, runtimeSecretPrefix+string(pvc.UID), metav1.GetOptions{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("override Secret remained after delete: %v", err)
	}
	stillOwned, err := client.CoreV1().Secrets(ns).Get(ctx, foreign.Name, metav1.GetOptions{})
	if err != nil || !maps.EqualFunc(stillOwned.Data, foreign.Data, bytes.Equal) {
		t.Fatal("runtime changed unrelated Secret")
	}
}

func TestRuntimeRejectsForeignOverrideSecret(t *testing.T) {
	ctx := t.Context()
	pvc := pvcSpec("games", dataPVCName("tenant"), "", "1Gi")
	pvc.UID = "pvc-uid"
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: pvc.Namespace, Name: runtimeSecretPrefix + string(pvc.UID)}}
	b := NewWithClient(Config{Namespace: pvc.Namespace}, fake.NewSimpleClientset(pvc, foreign))
	scroll := &domain.RuntimeScroll{Root: ref(pvc.Namespace, pvc.Name), ID: "tenant"}
	if _, err := b.DeploymentSecretKeys(ctx, scroll); err == nil {
		t.Fatal("read keys from unowned secret")
	}
	if err := b.ReplaceDeploymentSecrets(ctx, scroll, map[string]string{"TOKEN": "new"}); err == nil {
		t.Fatal("adopted unowned secret")
	}
	if err := b.removeDeploymentSecrets(ctx, scroll.Root); err == nil {
		t.Fatal("deleted unowned secret")
	}
}
