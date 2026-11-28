package kubernetes

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
)

const runtimeSecretPrefix = "druid-overrides-"

// Return the runtime's Secret or the empty object to create on its first write.
func (b *Backend) deploymentSecret(ctx context.Context, root string) (*corev1.Secret, bool, error) {
	ns, pvc, err := parseRef(root)
	if err != nil {
		return nil, false, err
	}
	claim, err := b.client.CoreV1().PersistentVolumeClaims(ns).Get(ctx, pvc, metav1.GetOptions{})
	if err != nil {
		return nil, false, err
	}
	name := runtimeSecretPrefix + string(claim.UID)
	secret, err := b.client.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		labels := baseLabels(pvc)
		labels[labelComponent] = "deployment-secrets"
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name: name, Namespace: ns, Labels: labels,
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(claim, corev1.SchemeGroupVersion.WithKind("PersistentVolumeClaim"))},
			},
			Type: corev1.SecretTypeOpaque,
		}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if claim.UID == "" || !metav1.IsControlledBy(secret, claim) || secret.Labels[labelComponent] != "deployment-secrets" || secret.Labels[labelManagedBy] != "druid" {
		return nil, false, fmt.Errorf("runtime does not own Secret %s/%s", ns, name)
	}
	return secret, true, nil
}

func (b *Backend) DeploymentSecretKeys(ctx context.Context, scroll *domain.RuntimeScroll) ([]string, error) {
	secret, _, err := b.deploymentSecret(ctx, scroll.Root)
	if apierrors.IsNotFound(err) {
		return nil, nil // A runtime without a PVC cannot have an owned override Secret.
	}
	if err != nil {
		return nil, err
	}
	return slices.Collect(maps.Keys(secret.Data)), nil
}

func (b *Backend) ReplaceDeploymentSecrets(ctx context.Context, scroll *domain.RuntimeScroll, overrides map[string]string) error {
	data := make(map[string][]byte, len(overrides))
	for key, value := range overrides {
		if !domain.ValidSecretKey(key) || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return ports.ErrInvalidDeploymentSecrets
		}
		data[key] = []byte(value)
	}
	return retry.OnError(retry.DefaultRetry, func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }, func() error {
		secret, exists, err := b.deploymentSecret(ctx, scroll.Root)
		if err != nil {
			return err
		}
		if maps.EqualFunc(secret.Data, data, bytes.Equal) {
			return nil
		}
		secret.Data = data
		secrets := b.client.CoreV1().Secrets(secret.Namespace)
		if exists {
			_, err = secrets.Update(ctx, secret, metav1.UpdateOptions{})
		} else {
			_, err = secrets.Create(ctx, secret, metav1.CreateOptions{})
		}
		return err
	})
}

func (b *Backend) removeDeploymentSecrets(ctx context.Context, root string) error {
	secret, exists, err := b.deploymentSecret(ctx, root)
	if apierrors.IsNotFound(err) {
		return nil // A deleted PVC also garbage collects its Secret.
	}
	if err != nil || !exists {
		return err
	}
	err = b.client.CoreV1().Secrets(secret.Namespace).Delete(ctx, secret.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &secret.UID},
	})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func (b *Backend) prepareDeploymentSecrets(ctx context.Context, command ports.RuntimeCommand) (ports.RuntimeCommand, error) {
	if len(command.Secrets.Declarations) == 0 || !slices.ContainsFunc(command.Command.Procedures, func(p *domain.Procedure) bool { return p != nil && p.IsContainer() }) {
		return command, nil
	}
	secret, _, err := b.deploymentSecret(ctx, command.Root)
	if err != nil {
		return command, err
	}
	defaults := make(map[string]string)
	var keys, missing []string
	for _, d := range command.Secrets.Declarations {
		if value, ok := secret.Data[d.Name]; ok {
			if !utf8.Valid(value) || bytes.IndexByte(value, 0) >= 0 {
				return command, ports.ErrInvalidDeploymentSecrets
			}
			keys = append(keys, d.Name)
		} else if d.Default != nil {
			// Kubernetes expands $(VAR) in literal env entries unless $ is doubled.
			defaults[d.Name] = strings.ReplaceAll(*d.Default, "$", "$$")
		} else {
			missing = append(missing, d.Name)
		}
	}
	if len(missing) > 0 {
		return command, fmt.Errorf("missing deployment secrets: %s", strings.Join(missing, ", "))
	}

	def := *command.Command
	def.Procedures = slices.Clone(def.Procedures)
	command.ProcedureEnv = maps.Clone(command.ProcedureEnv)
	if command.ProcedureEnv == nil {
		command.ProcedureEnv = make(map[string]map[string]string)
	}
	for i, proc := range def.Procedures {
		if proc == nil || !proc.IsContainer() {
			continue
		}
		name := domain.ProcedureName(command.Name, i, proc)
		env := command.ProcedureEnv[name]
		if env == nil {
			env = proc.Env
		}
		merged := maps.Clone(defaults)
		maps.Copy(merged, env)
		command.ProcedureEnv[name] = merged
		copy := *proc
		copy.RuntimeSecretName = secret.Name
		copy.RuntimeSecretKeys = keys
		def.Procedures[i] = &copy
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
