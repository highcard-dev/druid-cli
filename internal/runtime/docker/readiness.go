package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/google/uuid"
	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/readiness"
	"github.com/highcard-dev/daemon/internal/utils/logger"
	"go.uber.org/zap"
)

const gateRole = "readiness-frontend"
const gateWorkerAlias = "druid.readiness-worker"
const gateSpecLabel = "druid.readiness-spec"
const gateNetworkRole = "readiness-backend"

func gateName(root, resource string) string {
	return "druid-ready-" + rootHash(root) + "-" + rootHash(resource)
}

func (b *Backend) ensureBridge(ctx context.Context, name, root, role string) error {
	net, err := b.client.NetworkInspect(ctx, name, network.InspectOptions{})
	if cerrdefs.IsNotFound(err) {
		_, err = b.client.NetworkCreate(ctx, name, network.CreateOptions{Driver: "bridge", Labels: map[string]string{dockerLabelRootHash: rootHash(root), dockerLabelRole: role}})
		if err == nil {
			return nil
		}
		// Concurrent command invocations can both see the bridge missing.
		net, err = b.client.NetworkInspect(ctx, name, network.InspectOptions{})
	}
	if err != nil {
		return err
	}
	if net.Labels[dockerLabelRootHash] != rootHash(root) || (role == gateNetworkRole && net.Labels[dockerLabelRole] != role) {
		return fmt.Errorf("Docker network %q belongs to another workload", name)
	}
	return nil
}

func (b *Backend) configureGatedWorker(ctx context.Context, root, resource string, config *container.Config, host *container.HostConfig) error {
	if b.config.WorkerImage == "" {
		return fmt.Errorf("procedure readiness requires a Docker worker image")
	}
	bridge := gateName(root, resource) + "-net"
	if err := b.ensureBridge(ctx, bridge, root, gateNetworkRole); err != nil {
		return err
	}
	host.NetworkMode = container.NetworkMode(bridge)
	host.PortBindings = nil
	config.Labels[gateWorkerAlias] = "worker-" + uuid.NewString()
	return nil
}

func (b *Backend) ensureFrontend(ctx context.Context, root, command, resource, workerID string, p *domain.Procedure, ports []domain.Port, routing []domain.RuntimeRouteAssignment) error {
	probe, err := p.Readiness.Resolve(p, ports)
	if err != nil {
		return err
	}
	if probe.Port < 1 || probe.Port > 65535 {
		return fmt.Errorf("invalid resolved readiness port")
	}
	cfg, bindings, err := containerSpec(command, p, root, ports, routing, nil)
	if err != nil {
		return err
	}
	spec := readiness.Config{Probe: probe}
	seen := map[int]bool{}
	aliases := []string{}
	for _, ep := range p.ExpectedPorts {
		port := portsByName(ports)[ep.Name].Port
		if port < 1 || port > 65535 {
			return fmt.Errorf("invalid readiness application port %q", ep.Name)
		}
		if !seen[port] {
			spec.Ports = append(spec.Ports, port)
			seen[port] = true
		}
		aliases = append(aliases, procedurePortAlias(ep.Name))
	}
	sort.Ints(spec.Ports)
	sort.Strings(aliases)
	payload, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	identity, err := json.Marshal([]any{spec, bindings.PortBindings, aliases, b.config.WorkerImage})
	if err != nil {
		return err
	}
	name := gateName(root, resource)
	bridge := deploymentNetworkName(root)
	if _, err := b.ensureDeploymentNetwork(ctx, root); err != nil {
		return err
	}
	worker, err := b.client.ContainerInspect(ctx, workerID)
	if err != nil {
		return err
	}
	if worker.Config.Labels[gateWorkerAlias] == "" || worker.HostConfig.NetworkMode != container.NetworkMode(name+"-net") || len(worker.HostConfig.PortBindings) != 0 {
		return fmt.Errorf("active legacy listener requires a stop and start to enable readiness")
	}
	gate, err := b.client.ContainerInspect(ctx, name)
	id := ""
	if err == nil {
		if gate.Config.Labels[dockerLabelRole] != gateRole || gate.Config.Labels[dockerLabelRootHash] != rootHash(root) {
			return fmt.Errorf("frontend name %s is occupied", name)
		}
		if gate.Config.Labels[gateSpecLabel] != rootHash(string(identity)) {
			if err := b.client.ContainerRemove(ctx, gate.ID, container.RemoveOptions{Force: true}); err != nil {
				return err
			}
		} else {
			id = gate.ID
		}
	} else if !cerrdefs.IsNotFound(err) {
		return err
	}
	if id == "" {
		if err := b.pullImage(ctx, b.config.WorkerImage); err != nil {
			return err
		}
		created, err := b.client.ContainerCreate(ctx, &container.Config{
			Image: b.config.WorkerImage, Entrypoint: []string{"druid"}, Cmd: []string{"readiness-gate", "serve", string(payload)}, ExposedPorts: cfg.ExposedPorts,
			Labels: map[string]string{dockerLabelRootHash: rootHash(root), dockerLabelRole: gateRole, dockerLabelCommand: command, dockerLabelResource: resource, gateSpecLabel: rootHash(string(identity))},
		}, &container.HostConfig{NetworkMode: container.NetworkMode(bridge), PortBindings: bindings.PortBindings, RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped}}, &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{bridge: {Aliases: aliases}, name + "-net": {Aliases: aliases}}}, nil, name)
		if err != nil {
			return err
		}
		id = created.ID
	}
	if err := b.client.ContainerStart(ctx, id, container.StartOptions{}); err != nil && !cerrdefs.IsNotModified(err) {
		return err
	}
	// Serving starts unready, including when the daemon is recovering from a
	// timeout during creation. The periodic observer retries a starting frontend.
	return nil
}

func (b *Backend) gateControl(ctx context.Context, id string, req readiness.Request) (readiness.Status, error) {
	var status readiness.Status
	exec, err := b.client.ContainerExecCreate(ctx, id, container.ExecOptions{Cmd: []string{"druid", "readiness-gate", "control"}, AttachStdin: true, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return status, err
	}
	conn, err := b.client.ContainerExecAttach(ctx, exec.ID, container.ExecAttachOptions{})
	if err != nil {
		return status, err
	}
	defer conn.Close()
	conn.Conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := json.NewEncoder(conn.Conn).Encode(req); err != nil {
		return status, err
	}
	if err := conn.CloseWrite(); err != nil {
		return status, err
	}
	var output bytes.Buffer
	if _, err := stdcopy.StdCopy(&output, io.Discard, conn.Reader); err != nil {
		return status, err
	}
	err = json.Unmarshal(output.Bytes(), &status)
	return status, err
}

func (b *Backend) syncFrontend(ctx context.Context, item container.Summary) error {
	b.gateMu.Lock()
	defer b.gateMu.Unlock()
	current, err := b.gateControl(ctx, item.ID, readiness.Request{})
	if err != nil {
		return err
	}
	workers, err := b.client.ContainerList(ctx, container.ListOptions{Filters: filters.NewArgs(filters.Arg("label", dockerLabelRole+"="+dockerRoleProcedure), filters.Arg("label", dockerLabelRootHash+"="+item.Labels[dockerLabelRootHash]), filters.Arg("label", dockerLabelResource+"="+item.Labels[dockerLabelResource]), filters.Arg("label", gateWorkerAlias))})
	if err != nil {
		return err
	}
	next := readiness.Member{}
	if len(workers) == 1 {
		w, err := b.client.ContainerInspect(ctx, workers[0].ID)
		if err != nil && !cerrdefs.IsNotFound(err) {
			return err
		}
		if err == nil && w.State.Running && !w.State.Paused && !w.State.Restarting {
			next = readiness.Member{Identity: w.ID + "/" + w.State.StartedAt, Host: w.Config.Labels[gateWorkerAlias]}
		}
	}
	if next == current.Member {
		return nil
	}
	_, err = b.gateControl(ctx, item.ID, readiness.Request{Epoch: current.Epoch, Revision: current.Revision, Member: &next})
	return err
}

// Watch only worker/frontend lifecycle events. A periodic relist also repairs
// a missed event or an unavailable frontend after the daemon restarts.
func (b *Backend) WatchReadiness(ctx context.Context) {
	reconcile := func() {
		gates, err := b.client.ContainerList(ctx, container.ListOptions{Filters: filters.NewArgs(filters.Arg("label", dockerLabelRole+"="+gateRole))})
		if err != nil {
			return
		}
		for _, gate := range gates {
			if err := b.syncFrontend(ctx, gate); err != nil && !errors.Is(err, context.Canceled) {
				logger.Log().Debug("Readiness frontend unavailable", zap.Error(err))
			}
		}
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		messages, errs := b.client.Events(ctx, events.ListOptions{Filters: filters.NewArgs(filters.Arg("type", "container"), filters.Arg("label", dockerLabelRootHash), filters.Arg("event", "start"), filters.Arg("event", "die"), filters.Arg("event", "pause"), filters.Arg("event", "unpause"))})
		reconcile()
	connected:
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				reconcile()
			case _, ok := <-messages:
				if !ok {
					break connected
				}
				reconcile()
			case <-errs:
				break connected
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (b *Backend) removeGateNetworks(ctx context.Context, root string, all bool) error {
	args := filters.NewArgs(filters.Arg("label", dockerLabelRootHash+"="+rootHash(root)))
	networks, err := b.client.NetworkList(ctx, network.ListOptions{Filters: args})
	if err != nil {
		return err
	}
	for _, n := range networks {
		if n.Labels[dockerLabelRole] != gateNetworkRole {
			continue
		}
		if !all {
			// Only remove empty bridges left after the requested command stopped.
			ins, err := b.client.NetworkInspect(ctx, n.ID, network.InspectOptions{})
			if err != nil {
				if cerrdefs.IsNotFound(err) {
					continue
				}
				return err
			}
			if len(ins.Containers) > 0 {
				continue
			}
		}
		if err := b.client.NetworkRemove(ctx, n.ID); err != nil && !cerrdefs.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// The worker's only attachment is its backend bridge. One small unprivileged
// relay per sibling port makes outbound service calls possible while keeping
// incoming traffic on the readiness frontend. Relays have no published ports.
func (b *Backend) ensureSiblingRelays(ctx context.Context, root, command, resource string, p *domain.Procedure, ports []domain.Port, declared map[string]bool) error {
	clientBridge := deploymentNetworkName(root)
	if _, err := b.ensureDeploymentNetwork(ctx, root); err != nil {
		return err
	}
	if err := b.pullImage(ctx, b.config.WorkerImage); err != nil {
		return err
	}
	own := map[string]bool{}
	for _, ep := range p.ExpectedPorts {
		own[ep.Name] = true
	}
	backend := gateName(root, resource) + "-net"
	for _, port := range ports {
		if _, exists := declared[port.Name]; !exists || own[port.Name] {
			continue
		}
		alias := procedurePortAlias(port.Name)
		name := gateName(root, resource) + "-to-" + rootHash(port.Name)
		args := []string{"readiness-gate", "relay", normalizeProtocol(port.Protocol), alias + "." + clientBridge, strconv.Itoa(port.Port)}
		relay, err := b.client.ContainerInspect(ctx, name)
		id := ""
		if err == nil {
			if relay.Config.Labels[dockerLabelRole] != "readiness-relay" || relay.Config.Labels[dockerLabelRootHash] != rootHash(root) {
				return fmt.Errorf("readiness relay name %s is occupied", name)
			}
			if slices.Equal(relay.Config.Cmd, args) && relay.Config.Image == b.config.WorkerImage {
				id = relay.ID
			} else if err = b.client.ContainerRemove(ctx, relay.ID, container.RemoveOptions{Force: true}); err != nil {
				return err
			}
		} else if !cerrdefs.IsNotFound(err) {
			return err
		}
		if id == "" {
			created, err := b.client.ContainerCreate(ctx, &container.Config{Image: b.config.WorkerImage, Entrypoint: []string{"druid"}, Cmd: args, Labels: map[string]string{dockerLabelRole: "readiness-relay", dockerLabelRootHash: rootHash(root), dockerLabelCommand: command, dockerLabelResource: resource}},
				&container.HostConfig{NetworkMode: container.NetworkMode(clientBridge), RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped}},
				&network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{clientBridge: {}, backend: {Aliases: []string{alias}}}}, nil, name)
			if err != nil {
				return err
			}
			id = created.ID
		}
		if err := b.client.ContainerStart(ctx, id, container.StartOptions{}); err != nil && !cerrdefs.IsNotModified(err) {
			return err
		}
	}
	return nil
}
