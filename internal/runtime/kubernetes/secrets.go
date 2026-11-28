package kubernetes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/util/retry"
)

const secretGeneration = "druid.gg/secret-generation"
const effectiveSecretsComponent = "deployment-secrets"

func (b *Backend) SyncDeploymentSecrets(ctx context.Context, scroll *domain.RuntimeScroll, binding domain.DeploymentSecretBinding, overrides map[string]string) error {
	if overrides != nil || binding.SourceName == "" {
		return ports.ErrInvalidSecretSync
	}
	return b.reconcileSecretProjection(ctx, scroll, &binding, true)
}

func (b *Backend) ReconcileDeploymentSecretManifest(ctx context.Context, scroll *domain.RuntimeScroll) error {
	return b.reconcileSecretProjection(ctx, scroll, scroll.Secrets.Binding, false)
}

func (b *Backend) reconcileSecretProjection(ctx context.Context, scroll *domain.RuntimeScroll, binding *domain.DeploymentSecretBinding, exactGeneration bool) error {
	current, _, err := b.projectSecrets(ctx, scroll.Root, scroll.ID, scroll.ArtifactDigest, binding, scroll.Secrets.Declarations, exactGeneration)
	if err != nil {
		return err
	}
	return b.pruneSecretProjections(ctx, scroll.Root, current)
}

func projectionLabels(pvc string) map[string]string {
	return map[string]string{labelManagedBy: "druid", labelComponent: effectiveSecretsComponent, labelScrollID: dnsLabel(pvc)}
}

func (b *Backend) projectSecrets(ctx context.Context, root, id, digest string, binding *domain.DeploymentSecretBinding, declarations []domain.SecretDeclaration, exactGeneration bool) (string, []string, error) {
	if binding == nil {
		return "", nil, errors.New("deployment secrets are not synchronized")
	}
	if binding.SourceName != id+"-user-defined" {
		return "", nil, ports.ErrInvalidSecretSync
	}
	ns, pvc, err := parseRef(root)
	if err != nil {
		return "", nil, err
	}
	secrets := b.client.CoreV1().Secrets(ns)
	// Binding/release identity controls the name. Owner rotation updates data
	// in place and never changes a running StatefulSet's template.
	hash := sha256.Sum256([]byte(binding.DeploymentUID + "\n" + root + "\n" + digest))
	name := fmt.Sprintf("druid-effective-%x", hash[:16])
	var missing []string
	err = retry.OnError(retry.DefaultRetry, func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }, func() error {
		effective, err := secrets.Get(ctx, name, metav1.GetOptions{})
		create := apierrors.IsNotFound(err)
		if err != nil && !create {
			return err
		}
		source, err := secrets.Get(ctx, binding.SourceName, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("read deployment secret source: %w", err)
		}
		owner := metav1.GetControllerOf(source)
		if owner == nil || owner.APIVersion != "druid.highcard.dev/v1" || owner.Kind != "ScrollDeployment" || owner.Name != id || string(owner.UID) != binding.DeploymentUID || source.DeletionTimestamp != nil {
			return ports.ErrSecretConflict
		}
		var generation int64
		if raw, ok := source.Annotations[secretGeneration]; ok {
			generation, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || generation < 0 {
				return errors.New("invalid deployment secret generation")
			}
		}
		if generation < binding.Generation || exactGeneration && generation != binding.Generation {
			return ports.ErrSecretConflict
		}
		overrides := make(map[string]string, len(source.Data))
		for key, value := range source.Data {
			if !domain.ValidSecretKey(key) || !utf8.Valid(value) || bytes.IndexByte(value, 0) >= 0 {
				return errors.New("invalid deployment secret source")
			}
			overrides[key] = string(value)
		}
		values, absent := domain.ResolveDeploymentSecrets(declarations, overrides)
		missing = absent
		data := make(map[string][]byte, len(values))
		for key, value := range values {
			data[key] = []byte(value)
		}
		if create {
			if len(declarations) == 0 {
				return nil
			}
			effective = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: projectionLabels(pvc), OwnerReferences: []metav1.OwnerReference{*owner}}, Type: corev1.SecretTypeOpaque, Data: data}
			_, err = secrets.Create(ctx, effective, metav1.CreateOptions{})
			return err
		}
		if !metav1.IsControlledBy(effective, &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{UID: owner.UID}}) || effective.Labels[labelManagedBy] != "druid" || effective.Labels[labelComponent] != effectiveSecretsComponent || effective.Labels[labelScrollID] != dnsLabel(pvc) {
			return ports.ErrSecretConflict
		}
		if maps.EqualFunc(effective.Data, data, bytes.Equal) {
			return nil
		}
		effective.Data = data
		_, err = secrets.Update(ctx, effective, metav1.UpdateOptions{})
		return err
	})
	return name, missing, err
}

func (b *Backend) prepareDeploymentSecrets(ctx context.Context, command ports.RuntimeCommand) (ports.RuntimeCommand, error) {
	if len(command.Secrets.Declarations) == 0 || !slices.ContainsFunc(command.Command.Procedures, func(p *domain.Procedure) bool { return p != nil && p.IsContainer() }) {
		return command, nil
	}
	name, missing, err := b.projectSecrets(ctx, command.Root, command.ScrollID, command.ArtifactDigest, command.Secrets.Binding, command.Secrets.Declarations, false)
	if err != nil {
		return command, err
	}
	if len(missing) > 0 {
		return command, fmt.Errorf("missing deployment secrets: %s", strings.Join(missing, ", "))
	}
	def := *command.Command
	def.Procedures = make([]*domain.Procedure, len(command.Command.Procedures))
	keys := make([]string, 0, len(command.Secrets.Declarations))
	for _, d := range command.Secrets.Declarations {
		keys = append(keys, d.Name)
	}
	for i, proc := range command.Command.Procedures {
		if proc != nil {
			next := *proc
			if proc.IsContainer() {
				next.RuntimeSecretName = name
				next.RuntimeSecretKeys = keys
			}
			def.Procedures[i] = &next
		}
	}
	command.Command = &def
	return command, nil
}

func procedureEnvVars(env map[string]string, procedure *domain.Procedure) []corev1.EnvVar {
	result := envVars(env)
	for _, key := range procedure.RuntimeSecretKeys {
		result = append(result, corev1.EnvVar{Name: key, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: procedure.RuntimeSecretName}, Key: key}}})
	}
	return result
}

// An empty current name is used only after DeleteRuntime has stopped workloads.
func (b *Backend) pruneSecretProjections(ctx context.Context, root, current string) error {
	ns, pvc, err := parseRef(root)
	if err != nil {
		return err
	}
	secrets := b.client.CoreV1().Secrets(ns)
	items, err := secrets.List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(projectionLabels(pvc)).String()})
	if err != nil {
		return err
	}
	obsolete := slices.DeleteFunc(items.Items, func(secret corev1.Secret) bool {
		owner := metav1.GetControllerOf(&secret)
		return secret.Name == current || !strings.HasPrefix(secret.Name, "druid-effective-") || owner == nil || owner.APIVersion != "druid.highcard.dev/v1" || owner.Kind != "ScrollDeployment" || dataPVCName(owner.Name) != pvc
	})
	if len(obsolete) == 0 {
		return nil
	}
	inUse := map[string]bool{}
	if current != "" {
		inUse, err = b.referencedSecretNames(ctx, ns, pvc)
		if err != nil {
			return err
		}
	}
	for _, item := range obsolete {
		if inUse[item.Name] {
			continue
		}
		uid := item.UID
		if err := secrets.Delete(ctx, item.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// Retain a projection while a Pod or workload template can still start a
// container against it, including during asynchronous controller deletion.
func (b *Backend) referencedSecretNames(ctx context.Context, namespace, pvc string) (map[string]bool, error) {
	list := metav1.ListOptions{LabelSelector: labels.Set{labelScrollID: dnsLabel(pvc)}.AsSelector().String()}
	pods, err := b.client.CoreV1().Pods(namespace).List(ctx, list)
	if err != nil {
		return nil, err
	}
	jobs, err := b.client.BatchV1().Jobs(namespace).List(ctx, list)
	if err != nil {
		return nil, err
	}
	sets, err := b.client.AppsV1().StatefulSets(namespace).List(ctx, list)
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	collect := func(containers []corev1.Container) {
		for _, c := range containers {
			for _, env := range c.Env {
				if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil {
					used[env.ValueFrom.SecretKeyRef.Name] = true
				}
			}
		}
	}
	visit := func(spec *corev1.PodSpec) {
		collect(spec.InitContainers)
		collect(spec.Containers)
	}
	for _, pod := range pods.Items {
		visit(&pod.Spec)
	}
	for _, job := range jobs.Items {
		visit(&job.Spec.Template.Spec)
	}
	for _, set := range sets.Items {
		visit(&set.Spec.Template.Spec)
	}
	return used, nil
}
