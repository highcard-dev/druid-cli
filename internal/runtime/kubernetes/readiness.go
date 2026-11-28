package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/highcard-dev/daemon/internal/core/domain"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const readinessRevisionLabel = "druid.gg/readiness-revision"
const readinessGatedLabel = "druid.gg/readiness-gated"

type servicePhase struct {
	finite    bool
	gated     map[string]bool
	procedure string
	revision  string
}

func applyReadiness(set *appsv1.StatefulSet, procedure *domain.Procedure, ports []domain.Port) (string, error) {
	if procedure.Readiness == nil {
		return "", nil
	}
	c, err := procedure.Readiness.Resolve(procedure, ports)
	if err != nil {
		return "", err
	}
	if c.Port < 1 || c.Port > 65535 {
		return "", fmt.Errorf("readiness port has no valid local number")
	}
	probe := &corev1.Probe{InitialDelaySeconds: c.InitialDelaySeconds, PeriodSeconds: c.PeriodSeconds, TimeoutSeconds: c.TimeoutSeconds, SuccessThreshold: c.SuccessThreshold, FailureThreshold: c.FailureThreshold}
	port := intstr.FromInt(c.Port)
	if c.Kind == "http" {
		probe.HTTPGet = &corev1.HTTPGetAction{Path: c.Path, Port: port}
	} else {
		probe.TCPSocket = &corev1.TCPSocketAction{Port: port}
	}
	set.Spec.Template.Spec.Containers[0].ReadinessProbe = probe
	revisionBytes, err := json.Marshal(set.Spec.Template.Spec)
	if err != nil {
		return "", err
	}
	revision := shortHash(string(revisionBytes))
	set.Spec.Template.Labels[readinessRevisionLabel] = revision
	return revision, nil
}

func (b *Backend) observePortReadiness(ctx context.Context, ns, root, command, port string, idx int, now time.Time) *domain.PortReadiness {
	status := &domain.PortReadiness{State: "unknown", Reason: "ObservationUnavailable", Desired: 1, ObservedAt: now}
	set, err := b.client.AppsV1().StatefulSets(ns).Get(ctx, procedureResourceName(root, command, idx), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		status.State = "notReady"
		status.Reason = "NoCandidate"
		return status
	}
	if err != nil {
		return status
	}
	if set.Spec.Replicas != nil {
		status.Desired = int(*set.Spec.Replicas)
	}
	revision := set.Spec.Template.Labels[readinessRevisionLabel]
	status.Generation = fmt.Sprintf("%s/%d", set.UID, set.Generation)
	if revision == "" {
		status.State = "notReady"
		status.Reason = "NoCandidate"
		return status
	}
	pods, err := b.client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: labels.Set(set.Spec.Selector.MatchLabels).AsSelector().String()})
	if err != nil {
		return status
	}
	service := portServiceName(root, port)
	endpoints, err := b.client.DiscoveryV1().EndpointSlices(ns).List(ctx, metav1.ListOptions{LabelSelector: labels.Set{"kubernetes.io/service-name": service}.AsSelector().String()})
	if err != nil {
		return status
	}
	admitted := map[types.UID]bool{}
	for _, slice := range endpoints.Items {
		for _, ep := range slice.Endpoints {
			if ep.TargetRef != nil && ep.Conditions.Ready != nil && *ep.Conditions.Ready && (ep.Conditions.Terminating == nil || !*ep.Conditions.Terminating) {
				admitted[ep.TargetRef.UID] = true
			}
		}
	}
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp != nil || !metav1.IsControlledBy(&pod, set) || !admitted[pod.UID] || pod.Labels[readinessRevisionLabel] != revision {
			continue
		}
		for _, c := range pod.Status.ContainerStatuses {
			if c.Name == "main" && c.Ready {
				status.Ready++
			}
		}
	}
	status.State = "notReady"
	status.Reason = "NoReadyEndpoint"
	if status.Ready > 0 {
		status.State = "ready"
		status.Reason = ""
	}
	return status
}
