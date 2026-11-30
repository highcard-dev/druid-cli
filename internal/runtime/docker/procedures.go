package docker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"

	"github.com/docker/docker/api/types/container"
	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	"github.com/highcard-dev/daemon/internal/utils/logger"
	"go.uber.org/zap"
)

func (b *Backend) RunCommand(command ports.RuntimeCommand) (*int, error) {
	for idx, procedure := range command.Command.Procedures {
		procedureName := domain.ProcedureName(command.Name, idx, procedure)
		if procedure.Replicas != nil && *procedure.Replicas != 1 {
			logger.Log().Warn("Docker will run one replica",
				zap.String("scroll_id", command.ScrollID),
				zap.String("command", command.Name),
				zap.String("procedure", procedureName),
				zap.Int32("requested_replicas", *procedure.Replicas),
			)
		}
		if len(command.ReadinessPorts) > 0 {
			routed := *procedure
			routed.ExpectedPorts = procedure.RoutablePorts(command.ReadinessPorts, command.Command.Run != domain.RunModePersistent)
			procedure = &routed
		}
		env := command.ProcedureEnv[procedureName]
		if env == nil {
			env = procedure.Env
		}
		if !procedure.IsSignal() && len(command.Secrets.Declarations) > 0 {
			resolved, err := b.secretsForProcedure(command)
			if err != nil {
				return nil, err
			}
			env = maps.Clone(env)
			if env == nil {
				env = make(map[string]string)
			}
			for key, value := range resolved {
				if _, exists := env[key]; exists {
					return nil, fmt.Errorf("environment conflicts with deployment secret %s", key)
				}
				env[key] = value
			}
			copyProcedure := *procedure
			copyProcedure.RuntimeSecretKeys = make([]string, 0, len(resolved))
			for key := range resolved {
				copyProcedure.RuntimeSecretKeys = append(copyProcedure.RuntimeSecretKeys, key)
			}
			procedure = &copyProcedure
		}
		if command.WorkloadAPIURL != "" {
			env = maps.Clone(env)
			if env == nil {
				env = make(map[string]string)
			}
			env["DRUID_TOKEN_FILE"] = ""
			env["DRUID_API_URL"] = command.WorkloadAPIURL + "/" + url.PathEscape(command.ScrollID)
		}
		logger.Log().Info("Starting Docker procedure",
			zap.String("scroll_id", command.ScrollID),
			zap.String("command", command.Name),
			zap.String("procedure", procedureName),
			zap.String("resource", procedureResourceName(command.Name, idx)),
			zap.String("run_mode", string(command.Command.Run)),
			zap.String("image", procedure.Image),
			zap.Bool("signal", procedure.IsSignal()),
			zap.Int("expected_ports", len(procedure.ExpectedPorts)),
		)
		if command.Command.Run == domain.RunModePersistent {
			if procedure.IsSignal() {
				b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusRunning, nil)
				if err := b.signal(command.Root, procedure.Target, procedure.Signal); err != nil {
					b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusError, nil)
					return nil, err
				}
				b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusDone, nil)
				continue
			}
			if procedure.Image == "" {
				return nil, fmt.Errorf("docker runtime procedure %s requires image", procedureName)
			}
			b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusRunning, nil)
			if err := b.startPersistentContainer(command.Name, procedureName, procedureResourceName(command.Name, idx), procedure, command.Root, command.Ports, command.Routing, env, command.ReadinessPorts); err != nil {
				b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusError, nil)
				return nil, err
			}
			continue
		}
		b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusRunning, nil)
		exitCode, err := b.runProcedure(command.Name, procedureName, procedureResourceName(command.Name, idx), procedure, command.Root, command.Ports, command.Routing, env)
		if err != nil {
			if exitCode != nil && *exitCode != 0 && procedure.IgnoreFailure {
				b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusDone, exitCode)
				continue
			}
			b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusError, exitCode)
			return exitCode, err
		}
		if exitCode != nil && *exitCode != 0 {
			if procedure.IgnoreFailure {
				b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusDone, exitCode)
				continue
			}
			b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusError, exitCode)
			return exitCode, nil
		}
		b.observeProcedureStatus(command, procedureName, domain.ScrollLockStatusDone, exitCode)
	}
	return nil, nil
}

func (b *Backend) observeProcedureStatus(command ports.RuntimeCommand, procedure string, status domain.ScrollLockStatus, exitCode *int) {
	if b.procedureStatusObserver == nil {
		return
	}
	b.procedureStatusObserver.ObserveProcedureStatus(ports.ProcedureStatusUpdate{
		RuntimeID: command.ScrollID,
		Command:   command.Name,
		Procedure: procedure,
		Status:    status,
		ExitCode:  exitCode,
	})
}

func (b *Backend) runProcedure(commandName string, procedureName string, resourceName string, procedure *domain.Procedure, root string, globalPorts []domain.Port, routing []domain.RuntimeRouteAssignment, env map[string]string) (*int, error) {
	if procedure.IsSignal() {
		return nil, b.signal(root, procedure.Target, procedure.Signal)
	}
	if procedure.Image == "" {
		return nil, fmt.Errorf("docker runtime procedure %s requires image", procedureName)
	}
	return b.runContainer(commandName, procedureName, resourceName, procedure, root, globalPorts, routing, env)
}

func (b *Backend) runContainer(commandName string, procedureName string, resourceName string, procedure *domain.Procedure, root string, globalPorts []domain.Port, routing []domain.RuntimeRouteAssignment, env map[string]string) (*int, error) {
	ctx := context.Background()
	if procedure.Image == "" {
		return nil, errors.New("docker image is required")
	}
	if err := b.ensureVolumeSubpathSupport(ctx, root, procedure.Mounts); err != nil {
		return nil, err
	}
	if err := b.ensureProcedureMountPaths(ctx, root, procedure.Mounts); err != nil {
		return nil, err
	}

	if err := b.pullImage(ctx, procedure.Image); err != nil {
		return nil, err
	}

	config, hostConfig, err := containerSpec(commandName, procedure, root, globalPorts, routing, env)
	if err != nil {
		return nil, err
	}
	config.Labels = dockerProcedureLabels(root, commandName, procedureName, resourceName, 0, config.Labels)
	selected, err := b.createOrReuseProcedureContainer(ctx, root, commandName, procedureName, resourceName, config, hostConfig, procedure.ExpectedPorts)
	if err != nil {
		return nil, dockerSetupError(err)
	}
	b.setContainer(procedureName, selected.ID)
	defer func() {
		b.clearContainer(procedureName)
	}()

	if selected.Start {
		if err := b.client.ContainerStart(ctx, selected.ID, container.StartOptions{}); err != nil {
			_ = b.client.ContainerRemove(context.Background(), selected.ID, container.RemoveOptions{Force: true})
			return nil, dockerSetupError(err)
		}
	}

	statusCh, errCh := b.client.ContainerWait(ctx, selected.ID, container.WaitConditionNotRunning)
	var exitCode int
	select {
	case waitErr := <-errCh:
		if waitErr != nil {
			return nil, waitErr
		}
	case status := <-statusCh:
		exitCode = int(status.StatusCode)
	}
	if exitCode == 0 {
		return &exitCode, nil
	}
	return &exitCode, &domain.CommandExecutionError{
		Command:  commandName,
		ExitCode: exitCode,
		Err:      b.containerFailureError(context.Background(), selected.ID, selected.Name, procedure.Image, exitCode),
	}
}

func (b *Backend) startPersistentContainer(commandName string, procedureName string, resourceName string, procedure *domain.Procedure, root string, globalPorts []domain.Port, routing []domain.RuntimeRouteAssignment, env map[string]string, declared map[string]bool) error {
	ctx := context.Background()
	if procedure.Image == "" {
		return errors.New("docker image is required")
	}
	if err := b.ensureVolumeSubpathSupport(ctx, root, procedure.Mounts); err != nil {
		return err
	}
	if err := b.ensureProcedureMountPaths(ctx, root, procedure.Mounts); err != nil {
		return err
	}
	if err := b.pullImage(ctx, procedure.Image); err != nil {
		return err
	}
	config, hostConfig, err := containerSpec(commandName, procedure, root, globalPorts, routing, env)
	if err != nil {
		return err
	}
	if procedure.Readiness != nil {
		if _, err := procedure.Readiness.Resolve(procedure, globalPorts); err != nil {
			return err
		}
		if err := b.configureGatedWorker(ctx, root, resourceName, config, hostConfig); err != nil {
			return err
		}
		if err := b.ensureSiblingRelays(ctx, root, commandName, resourceName, procedure, globalPorts, declared); err != nil {
			return err
		}
	}
	config.Labels = dockerProcedureLabels(root, commandName, procedureName, resourceName, 0, config.Labels)
	selected, err := b.createOrReuseProcedureContainer(ctx, root, commandName, procedureName, resourceName, config, hostConfig, procedure.ExpectedPorts)
	if err != nil {
		return dockerSetupError(err)
	}
	b.setContainer(procedureName, selected.ID)

	if selected.Start {
		if err := b.client.ContainerStart(ctx, selected.ID, container.StartOptions{}); err != nil {
			b.clearContainer(procedureName)
			_ = b.client.ContainerRemove(context.Background(), selected.ID, container.RemoveOptions{Force: true})
			return dockerSetupError(err)
		}
	}

	if procedure.Readiness != nil {
		if err := b.ensureFrontend(ctx, root, commandName, resourceName, selected.ID, procedure, globalPorts, routing); err != nil {
			return err
		}
	}
	go func() {
		statusCh, errCh := b.client.ContainerWait(context.Background(), selected.ID, container.WaitConditionNotRunning)
		select {
		case <-errCh:
		case status := <-statusCh:
			exitCode := int(status.StatusCode)
			if exitCode != 0 {
				logger.Log().Error("Docker persistent procedure exited",
					zap.String("container", selected.Name),
					zap.String("container_id", selected.ID),
					zap.String("image", procedure.Image),
					zap.Int("exit_code", exitCode),
					zap.Error(b.containerFailureError(context.Background(), selected.ID, selected.Name, procedure.Image, exitCode)),
				)
			}
		}
		b.clearContainer(procedureName)
	}()
	return nil
}
