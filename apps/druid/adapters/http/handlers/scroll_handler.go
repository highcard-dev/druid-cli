package handlers

import (
	"errors"

	"github.com/gofiber/fiber/v2"
	appservices "github.com/highcard-dev/daemon/apps/druid/core/services"
	"github.com/highcard-dev/daemon/internal/api"
	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

type ScrollHandler struct {
	supervisor                 *appservices.RuntimeSupervisor
	authorizer                 ports.AuthorizerServiceInterface
	allowUnauthenticatedPublic bool
}

func NewScrollHandler(supervisor *appservices.RuntimeSupervisor, authorizer ...ports.AuthorizerServiceInterface) *ScrollHandler {
	var auth ports.AuthorizerServiceInterface
	if len(authorizer) > 0 {
		auth = authorizer[0]
	}
	return &ScrollHandler{
		supervisor: supervisor,
		authorizer: auth,
	}
}

func (h *ScrollHandler) SetAllowUnauthenticatedPublic(allow bool) {
	h.allowUnauthenticatedPublic = allow
}

func registryCredentials(in *[]api.RegistryCredential) []domain.RegistryCredential {
	if in == nil || len(*in) == 0 {
		return nil
	}
	out := make([]domain.RegistryCredential, 0, len(*in))
	for _, credential := range *in {
		out = append(out, domain.RegistryCredential{
			Host:     credential.Host,
			Username: credential.Username,
			Password: credential.Password,
		})
	}
	return out
}

func (h *ScrollHandler) ListScrolls(c *fiber.Ctx) error {
	scrolls, err := h.supervisor.List()
	if err != nil {
		return err
	}
	return c.JSON(scrolls)
}

func (h *ScrollHandler) CreateScroll(c *fiber.Ctx) error {
	var request api.CreateScrollRequest
	if err := c.BodyParser(&request); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	name := ""
	if request.Name != nil && *request.Name != "" {
		name = *request.Name
	} else if request.Id != nil && *request.Id != "" {
		name = *request.Id
	}
	ownerID := ""
	if request.OwnerId != nil {
		ownerID = *request.OwnerId
	}
	namespace := ""
	if request.Namespace != nil {
		namespace = *request.Namespace
	}
	runtimeScroll, err := h.supervisor.CreateWithOwner(request.Artifact, name, ownerID, namespace, registryCredentials(request.RegistryCredentials))
	if err != nil {
		if errors.Is(err, domain.ErrRuntimeScrollAlreadyExists) {
			return fiber.NewError(fiber.StatusConflict, err.Error())
		}
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(runtimeScroll)
}

func (h *ScrollHandler) EnsureScroll(c *fiber.Ctx) error {
	var request api.EnsureScrollRequest
	if err := c.BodyParser(&request); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	name := ""
	if request.Name != nil && *request.Name != "" {
		name = *request.Name
	} else if request.Id != nil && *request.Id != "" {
		name = *request.Id
	}
	ownerID := ""
	if request.OwnerId != nil {
		ownerID = *request.OwnerId
	}
	namespace := ""
	if request.Namespace != nil {
		namespace = *request.Namespace
	}
	options := appservices.EnsureOptions{
		Artifact:            request.Artifact,
		Name:                name,
		OwnerID:             ownerID,
		Namespace:           namespace,
		RegistryCredentials: registryCredentials(request.RegistryCredentials),
	}
	runtimeScroll, err := h.supervisor.Ensure(options)
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) GetScroll(c *fiber.Ctx, id string) error {
	runtimeScroll, err := h.getScroll(id)
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) GetInstalledRelease(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	release, err := h.supervisor.InstalledRelease(c.UserContext(), id)
	if err != nil {
		return err
	}
	return c.JSON(release)
}

func (h *ScrollHandler) DeleteScroll(c *fiber.Ctx, id string) error {
	runtimeScroll, err := h.getScroll(id)
	if err != nil {
		return err
	}
	if err := h.supervisor.DeleteWithPolicy(id, c.QueryBool("purge_data", false)); err != nil {
		return err
	}
	return c.JSON(api.DeletedScroll{
		Id:     runtimeScroll.ID,
		Status: "deleted",
	})
}

func (h *ScrollHandler) StartScroll(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	runtimeScroll, err := h.supervisor.StartScroll(id)
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) StopScroll(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	runtimeScroll, err := h.supervisor.Stop(id)
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) UpdateScroll(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	var request api.UpdateScrollRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&request); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, err.Error())
		}
	}
	runtimeScroll, err := h.supervisor.Update(id, request.Artifact, registryCredentials(request.RegistryCredentials), request.ExpectedInstalledDigest)
	if err != nil {
		if errors.Is(err, appservices.ErrInstalledReleaseChanged) {
			return fiber.NewError(fiber.StatusConflict, err.Error())
		}
		if errors.Is(err, appservices.ErrUnacceptedUpdate) {
			return fiber.NewError(fiber.StatusBadRequest, err.Error())
		}
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) RunScrollCommand(c *fiber.Ctx, id string, command string, params api.RunScrollCommandParams) error {
	runtimeScroll, err := h.getScroll(id)
	if err != nil {
		return err
	}
	if params.Sync != nil && *params.Sync {
		updated, err := h.supervisor.RunAndWait(runtimeScroll.ID, command)
		if err != nil {
			return err
		}
		return c.JSON(updated)
	}
	updated, err := h.supervisor.RunWithContext(c.UserContext(), runtimeScroll.ID, command)
	if err != nil {
		return err
	}
	return c.JSON(updated)
}

func (h *ScrollHandler) GetScrollConfig(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	scrollFile, err := h.supervisor.ScrollFile(id)
	if err != nil {
		return err
	}
	return c.JSON(scrollFile)
}

func (h *ScrollHandler) GetScrollQueue(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	queue, err := h.supervisor.Queue(id)
	if err != nil {
		return err
	}
	return c.JSON(queue)
}

func (h *ScrollHandler) GetScrollConsoles(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	consoles, err := h.supervisor.Consoles(id)
	if err != nil {
		return err
	}
	return c.JSON(consoles)
}

func (h *ScrollHandler) GetDaemonScroll(c *fiber.Ctx) error {
	return h.GetScrollConfig(c, c.Params("id"))
}

func (h *ScrollHandler) RunDaemonCommand(c *fiber.Ctx) error {
	var request struct {
		Command string `json:"command"`
		Sync    bool   `json:"sync"`
	}
	if err := c.BodyParser(&request); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	if request.Command == "" {
		return fiber.NewError(fiber.StatusBadRequest, "command is required")
	}
	var err error
	if request.Sync {
		_, err = h.supervisor.RunAndWait(c.Params("id"), request.Command)
	} else {
		_, err = h.supervisor.RunWithContext(c.UserContext(), c.Params("id"), request.Command)
	}
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusOK)
}

func (h *ScrollHandler) GetDaemonQueue(c *fiber.Ctx) error {
	return h.GetScrollQueue(c, c.Params("id"))
}

func (h *ScrollHandler) GetDaemonConsoles(c *fiber.Ctx) error {
	return h.GetScrollConsoles(c, c.Params("id"))
}

func (h *ScrollHandler) GetDaemonPorts(c *fiber.Ctx) error {
	return h.GetScrollPorts(c, c.Params("id"))
}

func (h *ScrollHandler) GetScrollPorts(c *fiber.Ctx, id string) error {
	runtimeScroll, err := h.getScroll(id)
	if err != nil {
		return err
	}
	statuses, err := h.supervisor.Ports(runtimeScroll.ID)
	if err != nil {
		return err
	}
	return c.JSON(statuses)
}

func (h *ScrollHandler) GetScrollRoutingTargets(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	targets, err := h.supervisor.RoutingTargets(id)
	if err != nil {
		return err
	}
	return c.JSON(targets)
}

func (h *ScrollHandler) ApplyScrollRouting(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	var request struct {
		Assignments []domain.RuntimeRouteAssignment `json:"assignments"`
	}
	if err := c.BodyParser(&request); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	runtimeScroll, err := h.supervisor.ApplyRouting(id, request.Assignments)
	if errors.Is(err, appservices.ErrPrivatePortPublication) {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) GetScrollUIPackages(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	packages, err := h.supervisor.UIPackages(id)
	if err != nil {
		return err
	}
	if packages == nil {
		packages = domain.RuntimeUIPackages{}
	}
	return c.JSON(packages)
}

func (h *ScrollHandler) PublishScrollUIPackage(c *fiber.Ctx, id string, scope api.PublishScrollUIPackageParamsScope) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	var request api.PublishUIPackageRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&request); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, err.Error())
		}
	}
	withBuild := request.WithBuild != nil && *request.WithBuild
	runtimeScroll, err := h.supervisor.PublishUIPackage(id, string(scope), withBuild)
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) GetDaemonUIPackages(c *fiber.Ctx) error {
	return h.GetScrollUIPackages(c, c.Params("id"))
}

func (h *ScrollHandler) PublishDaemonUIPackage(c *fiber.Ctx) error {
	return h.PublishScrollUIPackage(c, c.Params("id"), api.PublishScrollUIPackageParamsScope(c.Params("scope")))
}

func (h *ScrollHandler) BackupScroll(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	var request api.RuntimeArtifactOperationRequest
	if err := c.BodyParser(&request); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	runtimeScroll, err := h.supervisor.Backup(id, request.Artifact, registryCredentials(request.RegistryCredentials))
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) RestoreScroll(c *fiber.Ctx, id string) error {
	if _, err := h.getScroll(id); err != nil {
		return err
	}
	var request api.RuntimeArtifactOperationRequest
	if err := c.BodyParser(&request); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	restart := false
	if request.Restart != nil {
		restart = *request.Restart
	}
	runtimeScroll, err := h.supervisor.Restore(id, request.Artifact, restart, registryCredentials(request.RegistryCredentials))
	if err != nil {
		return err
	}
	return c.JSON(runtimeScroll)
}

func (h *ScrollHandler) getScroll(id string) (*domain.RuntimeScroll, error) {
	runtimeScroll, err := h.supervisor.Get(id)
	if errors.Is(err, domain.ErrRuntimeScrollNotFound) {
		return nil, fiber.NewError(fiber.StatusNotFound, err.Error())
	}
	return runtimeScroll, err
}
