package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

// readObject rejects duplicated or null fields before decoding. All diagnostics
// crossing this boundary are fixed strings, including malformed request errors.
func readSecretObject(body []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(body) {
		return nil, ports.ErrInvalidSecretSync
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return nil, ports.ErrInvalidSecretSync
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		t, err := dec.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil, ports.ErrInvalidSecretSync
		}
		if _, dup := fields[key]; dup {
			return nil, ports.ErrInvalidSecretSync
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil || bytes.Equal(value, []byte("null")) {
			return nil, ports.ErrInvalidSecretSync
		}
		fields[key] = value
	}
	if _, err := dec.Token(); err != nil {
		return nil, ports.ErrInvalidSecretSync
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ports.ErrInvalidSecretSync
	}
	return fields, nil
}

func (h *ScrollHandler) SyncDeploymentSecrets(c *fiber.Ctx, id string) error {
	principal, _ := c.Locals("druid-workload-identity").(ports.RuntimeWorkloadIdentity)
	if principal.Kind != "operator" {
		return fiber.ErrForbidden
	}
	return h.syncDeploymentSecrets(c, id, false)
}

// This app is served exclusively by the owner-only Unix socket.
func NewDockerSecretSyncApp(h *ScrollHandler) *fiber.App {
	app := fiber.New(fiber.Config{DisableStartupMessage: true, ErrorHandler: ErrorHandler})
	app.Put("/api/v1/scrolls/:id/secrets", func(c *fiber.Ctx) error { return h.syncDeploymentSecrets(c, c.Params("id"), true) })
	return app
}

func (h *ScrollHandler) syncDeploymentSecrets(c *fiber.Ctx, id string, local bool) error {
	fields, err := readSecretObject(c.Body())
	if err != nil || len(fields) != 3 {
		return fiber.ErrBadRequest
	}
	var binding domain.DeploymentSecretBinding
	if json.Unmarshal(fields["deployment_uid"], &binding.DeploymentUID) != nil || json.Unmarshal(fields["generation"], &binding.Generation) != nil {
		return fiber.ErrBadRequest
	}
	var overrides map[string]string
	if local {
		raw, err := readSecretObject(fields["overrides"])
		if err != nil {
			return fiber.ErrBadRequest
		}
		overrides = make(map[string]string, len(raw))
		for key, data := range raw {
			var value string
			if json.Unmarshal(data, &value) != nil {
				return fiber.ErrBadRequest
			}
			overrides[key] = value
		}
	} else if json.Unmarshal(fields["source_name"], &binding.SourceName) != nil {
		return fiber.ErrBadRequest
	}
	err = h.supervisor.SyncDeploymentSecrets(c.UserContext(), id, binding, overrides)
	switch {
	case errors.Is(err, ports.ErrInvalidSecretSync):
		return fiber.ErrBadRequest
	case errors.Is(err, ports.ErrSecretConflict):
		return fiber.ErrConflict
	case errors.Is(err, domain.ErrRuntimeScrollNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return fiber.NewError(500, "deployment secret synchronization failed")
	default:
		return c.SendStatus(fiber.StatusNoContent)
	}
}
