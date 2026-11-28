package kubernetes

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestProjectedDeploymentSecretsRotateWithoutWorkloadChanges(t *testing.T) {
	const id, namespace = "tenant-a", "games"
	binding := domain.DeploymentSecretBinding{DeploymentUID: "uid-a", SourceName: id + "-user-defined", Generation: 1}
	source := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: binding.SourceName, Namespace: namespace, Annotations: map[string]string{secretGeneration: "1"}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "druid.highcard.dev/v1", Kind: "ScrollDeployment", Name: id, UID: "uid-a", Controller: ptrBool(true)}}}, Data: map[string][]byte{"PASSWORD": []byte("sentinel-test-only"), "EXTRA": []byte("unused")}}
	client := fake.NewSimpleClientset(source)
	b := NewWithClient(Config{Namespace: namespace}, client)
	fallback := "default-test-only"
	cmd := ports.RuntimeCommand{Root: ref(namespace, dataPVCName(id)), ScrollID: id, Name: "serve", ArtifactDigest: "digest-a", Secrets: domain.RuntimeSecretState{Binding: &binding, Declarations: []domain.SecretDeclaration{{Name: "PASSWORD"}, {Name: "PUBLIC", Default: &fallback}}}, Command: &domain.CommandInstructionSet{Procedures: []*domain.Procedure{{Image: "busybox"}, {Image: "busybox"}}}}
	prepared, err := b.prepareDeploymentSecrets(t.Context(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	sts, err := persistentStatefulSetSpec(namespace, cmd.Root, cmd.Name, "test", prepared.Command, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range append(sts.Spec.Template.Spec.InitContainers, sts.Spec.Template.Spec.Containers...) {
		if len(c.Env) != 2 || c.Env[0].ValueFrom.SecretKeyRef.Key != "PASSWORD" {
			t.Fatalf("incorrect projection refs: %#v", c.Env)
		}
	}
	spec, _ := json.Marshal(sts)
	if strings.Contains(string(spec), "sentinel-test-only") || strings.Contains(string(spec), fallback) {
		t.Fatal("literal added to workload spec")
	}
	name := prepared.Command.Procedures[0].RuntimeSecretName
	secret, _ := client.CoreV1().Secrets(namespace).Get(t.Context(), name, metav1.GetOptions{})
	if len(secret.Data) != 2 || string(secret.Data["PASSWORD"]) != "sentinel-test-only" {
		t.Fatal("incorrect effective values")
	}
	delete(source.Data, "PASSWORD")
	source.Annotations[secretGeneration] = "2"
	if _, err = client.CoreV1().Secrets(namespace).Update(t.Context(), source, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	runtime := &domain.RuntimeScroll{ID: id, Root: cmd.Root, ArtifactDigest: cmd.ArtifactDigest, Secrets: cmd.Secrets}
	if err := b.SyncDeploymentSecrets(t.Context(), runtime, binding, nil); !errors.Is(err, ports.ErrSecretConflict) {
		t.Fatalf("stale source accepted: %v", err)
	}
	binding.Generation = 2
	if err := b.SyncDeploymentSecrets(t.Context(), runtime, binding, nil); err != nil {
		t.Fatal(err)
	}
	secret, _ = client.CoreV1().Secrets(namespace).Get(t.Context(), name, metav1.GetOptions{})
	if _, ok := secret.Data["PASSWORD"]; ok {
		t.Fatal("stale required key")
	}
	if _, err := b.prepareDeploymentSecrets(t.Context(), cmd); err == nil {
		t.Fatal("launched without required key")
	}
	binding.DeploymentUID = "other"
	if err := b.SyncDeploymentSecrets(t.Context(), runtime, binding, nil); !errors.Is(err, ports.ErrSecretConflict) {
		t.Fatalf("accepted foreign source: %v", err)
	}
	if err := b.pruneSecretProjections(t.Context(), cmd.Root, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().Secrets(namespace).Get(t.Context(), binding.SourceName, metav1.GetOptions{}); err != nil {
		t.Fatal("removed canonical secret")
	}
}

func TestSecretManifestChangePrunesOnlyUnusedProjections(t *testing.T) {
	ctx := t.Context()
	const id, ns = "tenant", "games"
	dep := &domain.RuntimeScroll{ID: id, Root: ref(ns, dataPVCName(id)), ArtifactDigest: "v1"}
	binding := &domain.DeploymentSecretBinding{DeploymentUID: "uid", SourceName: id + "-user-defined"}
	dep.Secrets = domain.RuntimeSecretState{Binding: binding, Declarations: []domain.SecretDeclaration{{Name: "VALUE"}}}
	source := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: binding.SourceName, OwnerReferences: []metav1.OwnerReference{{APIVersion: "druid.highcard.dev/v1", Kind: "ScrollDeployment", Name: id, UID: "uid", Controller: ptrBool(true)}}}, Data: map[string][]byte{"VALUE": []byte("example")}}
	client := fake.NewSimpleClientset(source)
	b := NewWithClient(Config{Namespace: ns}, client)
	old, _, err := b.projectSecrets(ctx, dep.Root, id, dep.ArtifactDigest, binding, dep.Secrets.Declarations, true)
	if err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "serving", Labels: map[string]string{labelScrollID: dataPVCName(id)}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Env: []corev1.EnvVar{{ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: old}, Key: "VALUE"}}}}}}}}
	if _, err := client.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	dep.ArtifactDigest = "v2"
	if err := b.ReconcileDeploymentSecretManifest(ctx, dep); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().Secrets(ns).Get(ctx, old, metav1.GetOptions{}); err != nil {
		t.Fatal("pruned an active projection")
	}
	if err := client.CoreV1().Pods(ns).Delete(ctx, pod.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := b.ReconcileDeploymentSecretManifest(ctx, dep); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().Secrets(ns).Get(ctx, old, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("obsolete projection remains: %v", err)
	}
}
