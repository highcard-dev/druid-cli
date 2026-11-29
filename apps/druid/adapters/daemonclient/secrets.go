package daemonclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

func (c *OpenAPIClient) ReplaceDeploymentSecrets(ctx context.Context, id string, body io.Reader) error {
	if !c.usesUnixSocket {
		return fmt.Errorf("secrets replace requires the daemon Unix socket; use --daemon-socket")
	}
	res, err := c.client.ReplaceDeploymentSecretsWithBodyWithResponse(ctx, id, "application/json", body)
	if err != nil {
		return err
	}
	if res.StatusCode() != http.StatusNoContent {
		return fmt.Errorf("replacing deployment secrets failed (HTTP %d)", res.StatusCode())
	}
	return nil
}
