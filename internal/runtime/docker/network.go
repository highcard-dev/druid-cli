package docker

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/network"
)

func deploymentNetworkName(root string) string  { return "druid-net-" + rootHash(root) }
func procedurePortAlias(portName string) string { return "druid-port-" + rootHash(portName) }

func (b *Backend) ensureDeploymentNetwork(ctx context.Context, root string) (string, error) {
	name := deploymentNetworkName(root)
	existing, err := b.client.NetworkInspect(ctx, name, network.InspectOptions{})
	if errdefs.IsNotFound(err) {
		created, createErr := b.client.NetworkCreate(ctx, name, network.CreateOptions{Driver: "bridge", Labels: map[string]string{dockerLabelRootHash: rootHash(root)}})
		if createErr == nil {
			return created.ID, nil
		}
		if !errdefs.IsConflict(createErr) {
			return "", createErr
		}
		existing, err = b.client.NetworkInspect(ctx, name, network.InspectOptions{})
	}
	if err != nil {
		return "", err
	}
	if existing.Labels[dockerLabelRootHash] != rootHash(root) {
		return "", fmt.Errorf("Docker network %s is not owned by this runtime", name)
	}
	return existing.ID, nil
}

func (b *Backend) removeDeploymentNetwork(ctx context.Context, root string) error {
	existing, err := b.client.NetworkInspect(ctx, deploymentNetworkName(root), network.InspectOptions{})
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing.Labels[dockerLabelRootHash] != rootHash(root) {
		return nil
	}
	err = b.client.NetworkRemove(ctx, existing.ID)
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}
