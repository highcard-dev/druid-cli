package services

import (
	"errors"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	coreservices "github.com/highcard-dev/daemon/internal/core/services"
	"github.com/highcard-dev/daemon/internal/utils/logger"
	"go.uber.org/zap"
)

func (s *RuntimeSession) runCommand(cmd string, extraEnv ...map[string]map[string]string) error {
	command, err := s.scrollService.GetCommand(cmd)
	if err != nil {
		return err
	}

	logger.Log().Info("Running command",
		zap.String("cmd", cmd),
		zap.String("runMode", string(command.Run)),
	)

	s.mu.Lock()
	root := s.runtimeScroll.Root
	scrollID := s.runtimeScroll.ID
	scrollName := s.runtimeScroll.ScrollName
	routing := make([]domain.RuntimeRouteAssignment, len(s.runtimeScroll.Routing))
	copy(routing, s.runtimeScroll.Routing)
	reservations := append([]domain.Port(nil), s.runtimeScroll.ReservedPorts...)
	s.mu.Unlock()

	if root == "" {
		root = s.scrollService.GetCwd()
	}
	file := s.scrollService.GetFile()
	mergedPorts, err := mergeRuntimePorts(file.Ports, reservations)
	if err != nil {
		s.setCommandProcedureStatus(cmd, command, domain.ScrollLockStatusError, nil)
		return err
	}
	runtimePorts, err := resolveRuntimePorts(mergedPorts, routing, true)
	if err != nil {
		s.setCommandProcedureStatus(cmd, command, domain.ScrollLockStatusError, nil)
		return err
	}
	internalHosts := make(map[string]string, len(runtimePorts))
	for _, port := range runtimePorts {
		host, err := s.runtimeBackend.ResolveProcedureDNSName(root, port.Name)
		if err != nil {
			s.setCommandProcedureStatus(cmd, command, domain.ScrollLockStatusError, nil)
			return err
		}
		internalHosts[port.Name] = host
	}
	runtimeFile := *file
	runtimeFile.Ports = runtimePorts
	procedureEnv, err := coreservices.BuildRuntimeProcedureEnv(&runtimeFile, cmd, command, coreservices.RuntimeEnvContext{
		ScrollID:      scrollID,
		ScrollName:    scrollName,
		Backend:       s.runtimeBackend.Name(),
		InternalHosts: internalHosts,
		Routing:       routing,
	})
	if err != nil {
		s.setCommandProcedureStatus(cmd, command, domain.ScrollLockStatusError, nil)
		return err
	}
	var extraProcedureEnv map[string]map[string]string
	if len(extraEnv) > 0 {
		extraProcedureEnv = extraEnv[0]
	}
	for procedure, values := range extraProcedureEnv {
		if procedureEnv[procedure] == nil {
			procedureEnv[procedure] = map[string]string{}
		}
		for key, value := range values {
			procedureEnv[procedure][key] = value
		}
	}
	exitCode, err := s.runtimeBackend.RunCommand(ports.RuntimeCommand{
		ReadinessPorts: domain.ReadinessPorts(file.Commands),
		WorkloadAPIURL: s.workloadAPIURL,
		Name:           cmd,
		ScrollID:       scrollID,
		Command:        command,
		Root:           root,
		Ports:          runtimePorts,
		Routing:        routing,
		ProcedureEnv:   procedureEnv,
	})
	if err != nil {
		s.setCommandProcedureStatus(cmd, command, domain.ScrollLockStatusError, exitCode)
		return err
	}
	if exitCode != nil && *exitCode != 0 {
		s.setCommandProcedureStatus(cmd, command, domain.ScrollLockStatusError, exitCode)
		return &domain.CommandExecutionError{
			Command:  cmd,
			ExitCode: *exitCode,
			Err:      errors.New("command failed"),
		}
	}
	return nil
}

func (s *RuntimeSession) setCommandProcedureStatus(commandName string, command *domain.CommandInstructionSet, status domain.ScrollLockStatus, exitCode *int) {
	for idx, procedure := range command.Procedures {
		s.persistProcedureStatus(commandName, domain.ProcedureName(commandName, idx, procedure), status, exitCode)
	}
}
