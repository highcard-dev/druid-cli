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

// Read a JSON object with unique string keys and string values. Parser errors
// can quote the input, so keep diagnostics independent of the secret material.
func readSecretOverrides(body []byte) (map[string]string, error) {
	if !utf8.Valid(body) {
		return nil, fiber.ErrBadRequest
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return nil, fiber.ErrBadRequest
	}
	values := make(map[string]string)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, fiber.ErrBadRequest
		}
		if _, duplicate := values[key]; duplicate {
			return nil, fiber.ErrBadRequest
		}
		token, err = dec.Token()
		value, ok := token.(string)
		if err != nil || !ok {
			return nil, fiber.ErrBadRequest
		}
		values[key] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, fiber.ErrBadRequest
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fiber.ErrBadRequest
	}
	return values, nil
}

// The generated management route also exists on TCP. Only the kernel-reported
// transport of the owner-only Unix listener authorizes local secret writes.
func (h *ScrollHandler) ReplaceDeploymentSecrets(c *fiber.Ctx, id string) error {
	if c.Context().LocalAddr().Network() != "unix" {
		return fiber.ErrForbidden
	}
	values, err := readSecretOverrides(c.Body())
	if err != nil {
		return err
	}
	return deploymentSecretResponse(c, h.supervisor.ReplaceDeploymentSecrets(c.UserContext(), id, values))
}

func (h *ScrollHandler) requireDeploymentOwnerToken(c *fiber.Ctx) error {
	if h.authorizer == nil || c.Get("Authorization") == "" {
		return fiber.ErrUnauthorized
	}
	owner, err := h.authorizer.CheckHeader(c)
	if err != nil || owner == nil || owner.Subject == "" {
		return fiber.ErrUnauthorized
	}
	c.Locals(ownerLocal, owner.Subject)
	return c.Next()
}

func (h *ScrollHandler) getOwnerDeploymentSecretMetadata(c *fiber.Ctx) error {
	owner := c.Locals(ownerLocal).(string)
	metadata, err := h.supervisor.OwnedDeploymentSecretMetadata(c.UserContext(), c.Params("id"), owner)
	if err != nil {
		return deploymentSecretResponse(c, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(metadata)
}

func (h *ScrollHandler) replaceOwnerDeploymentSecrets(c *fiber.Ctx) error {
	owner := c.Locals(ownerLocal).(string)
	values, err := readSecretOverrides(c.Body())
	if err != nil {
		return err
	}
	return deploymentSecretResponse(c, h.supervisor.ReplaceOwnedDeploymentSecrets(c.UserContext(), c.Params("id"), owner, values))
}

func deploymentSecretResponse(c *fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ports.ErrInvalidDeploymentSecrets):
		return fiber.ErrBadRequest
	case errors.Is(err, ports.ErrDeploymentSecretsForbidden):
		return fiber.ErrForbidden
	case errors.Is(err, domain.ErrRuntimeScrollNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return fiber.NewError(500, "deployment secret operation failed")
	default:
		return c.SendStatus(fiber.StatusNoContent)
	}
}
