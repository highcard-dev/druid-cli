package services

import (
	"context"
	"errors"
	"regexp"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	coreservices "github.com/highcard-dev/daemon/internal/core/services"
	"github.com/highcard-dev/daemon/internal/utils/logger"
	"go.uber.org/zap"
)

var ErrUnacceptedUpdate = errors.New("update requires an explicitly accepted sha256 artifact reference")
var ErrInstalledReleaseChanged = errors.New("installed release changed; check updates again")
var acceptedUpdateReference = regexp.MustCompile(`^[^@\s]+@sha256:[a-f0-9]{64}$`)

func (s *RuntimeSupervisor) Update(id string, artifact string, registryCredentials []domain.RegistryCredential, expectedDigest *string) (*domain.RuntimeScroll, error) {
	if !acceptedUpdateReference.MatchString(artifact) {
		return nil, ErrUnacceptedUpdate
	}
	unlock := s.lockRuntimeOperation(id)
	defer unlock()
	runtimeScroll, err := s.store.GetScroll(id)
	if err != nil {
		return nil, err
	}
	if expectedDigest != nil {
		if !acceptedUpdateReference.MatchString("expected@" + *expectedDigest) {
			return nil, ErrUnacceptedUpdate
		}
		installed, err := s.installedRelease(runtimeScroll)
		if err != nil {
			return nil, err
		}
		if installed["digest"] != *expectedDigest {
			return nil, ErrInstalledReleaseChanged
		}
	}
	return s.updateExistingScroll(runtimeScroll, artifact, registryCredentials)
}

func (s *RuntimeSupervisor) updateExistingScroll(runtimeScroll *domain.RuntimeScroll, artifact string, registryCredentials []domain.RegistryCredential) (*domain.RuntimeScroll, error) {
	wasRunning := runtimeScroll.Status == domain.RuntimeScrollStatusRunning
	existingRouting := make([]domain.RuntimeRouteAssignment, len(runtimeScroll.Routing))
	copy(existingRouting, runtimeScroll.Routing)

	s.mu.Lock()
	session := s.sessions[runtimeScroll.ID]
	delete(s.sessions, runtimeScroll.ID)
	s.mu.Unlock()
	if session != nil {
		session.stopDeploymentQueue()
	}

	if wasRunning {
		if err := s.runtimeBackend.StopRuntime(runtimeScroll.Root); err != nil {
			runtimeScroll.Status = domain.RuntimeScrollStatusError
			runtimeScroll.LastError = err.Error()
			_ = s.store.UpdateScroll(runtimeScroll)
			return nil, err
		}
	}

	if s.workerCallbacks == nil || s.workerCallbackURL == "" {
		err := errors.New("worker callback URL is required for daemon update")
		runtimeScroll.Status = domain.RuntimeScrollStatusError
		runtimeScroll.LastError = err.Error()
		_ = s.store.UpdateScroll(runtimeScroll)
		return nil, err
	}
	runtimeScroll.InstalledReleaseState = domain.InstalledReleasePending
	if err := s.store.UpdateScroll(runtimeScroll); err != nil {
		return nil, err
	}
	materialized, err := s.runPullWorker(context.Background(), s.runtimeBackend, ports.RuntimeWorkerModeUpdate, runtimeScroll.ID, artifact, runtimeScroll.Root, registryCredentials, "")
	if err != nil {
		runtimeScroll.Status = domain.RuntimeScrollStatusError
		runtimeScroll.LastError = err.Error()
		_ = s.store.UpdateScroll(runtimeScroll)
		return nil, err
	}
	scrollService, err := coreservices.NewCachedScrollServiceWithPorts(materialized.Root, materialized.ScrollYAML, runtimeScroll.ReservedPorts)
	if err != nil {
		runtimeScroll.Status = domain.RuntimeScrollStatusError
		runtimeScroll.LastError = err.Error()
		_ = s.store.UpdateScroll(runtimeScroll)
		return nil, err
	}
	scroll := scrollService.GetCurrent()
	runtimeScroll.Artifact = materialized.Artifact
	if runtimeScroll.Artifact == "" {
		runtimeScroll.Artifact = artifact
	}
	runtimeScroll.ArtifactDigest = materialized.ArtifactDigest
	runtimeScroll.Root = materialized.Root
	runtimeScroll.ScrollName = scroll.Name
	runtimeScroll.Secrets.AcceptManifest(scrollService.GetFile())
	runtimeScroll.ScrollYAML = string(materialized.ScrollYAML)
	runtimeScroll.Procedures = domain.ProcedureStatusMap{}
	ports, err := mergeRuntimePorts(scroll.Ports, runtimeScroll.ReservedPorts)
	if err != nil {
		runtimeScroll.Status = domain.RuntimeScrollStatusError
		runtimeScroll.LastError = err.Error()
		_ = s.store.UpdateScroll(runtimeScroll)
		return nil, err
	}
	runtimeScroll.Routing = preserveRoutingAssignments(existingRouting, ports)
	runtimeScroll.InstalledReleaseState = domain.InstalledReleaseReady
	runtimeScroll.LastError = ""
	if wasRunning || runtimeScroll.Status == domain.RuntimeScrollStatusStopped {
		runtimeScroll.Status = domain.RuntimeScrollStatusStopped
	} else {
		runtimeScroll.Status = domain.RuntimeScrollStatusCreated
	}
	if err := s.store.UpdateScroll(runtimeScroll); err != nil {
		return nil, err
	}
	if err := s.publishDeclaredUI(runtimeScroll, scroll); err != nil {
		return nil, err
	}
	if wasRunning {
		return s.startScroll(runtimeScroll.ID)
	}
	return s.store.GetScroll(runtimeScroll.ID)
}

func preserveRoutingAssignments(assignments []domain.RuntimeRouteAssignment, ports []domain.Port) []domain.RuntimeRouteAssignment {
	if len(assignments) == 0 {
		return nil
	}
	names := map[string]struct{}{}
	for _, port := range ports {
		if port.Visibility != domain.PrivatePort {
			names[port.Name] = struct{}{}
		}
	}
	kept := make([]domain.RuntimeRouteAssignment, 0, len(assignments))
	for _, assignment := range assignments {
		name := assignment.PortName
		if name == "" {
			name = assignment.Name
		}
		if _, ok := names[name]; ok {
			kept = append(kept, assignment)
			continue
		}
		logger.Log().Warn("Dropping stale routing assignment after runtime update",
			zap.String("assignment", assignment.Name),
			zap.String("port_name", assignment.PortName),
		)
	}
	return kept
}
