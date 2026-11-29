package handlers

import (
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	commandmcp "github.com/highcard-dev/daemon/apps/druid/adapters/mcp"
	"github.com/highcard-dev/daemon/internal/api"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

type RouteHandlers struct {
	Server     *RuntimeServer
	Websocket  *WebsocketHandler
	Authorizer ports.AuthorizerServiceInterface
}

type RuntimeServer struct {
	*HealthHandler
	*ScrollHandler
}

func NewRuntimeServer(health *HealthHandler, scrolls *ScrollHandler) *RuntimeServer {
	return &RuntimeServer{HealthHandler: health, ScrollHandler: scrolls}
}

func RegisterRoutes(app *fiber.App, handlers RouteHandlers) {
	RegisterManagementRoutes(app, handlers)
	RegisterPublicRoutes(app, handlers)
}

func RegisterManagementRoutes(app *fiber.App, handlers RouteHandlers) {
	app.Use(func(ctx *fiber.Ctx) error {
		if ctx.Get("Authorization") != "" && ctx.Locals("druid-workload-identity") == nil && handlers.Authorizer == nil {
			return fiber.NewError(fiber.StatusForbidden, "command credentials cannot access management endpoints")
		}
		return ctx.Next()
	})
	if handlers.Authorizer != nil {
		app.Use(func(ctx *fiber.Ctx) error {
			if auth, err := handlers.Authorizer.CheckHeader(ctx); err != nil || (ctx.Get("Authorization") != "" && auth == nil) {
				return fiber.NewError(fiber.StatusUnauthorized, "invalid management credential")
			}
			return ctx.Next()
		})
	}
	api.RegisterHandlersWithOptions(app, handlers.Server, api.FiberServerOptions{})
	app.Get("/health", handlers.Server.GetHealthAuth)
	app.Get("/ws/v1/scrolls/:id/consoles/:console", websocket.New(handlers.Websocket.AttachConsole))
}

func RegisterPublicRoutes(app *fiber.App, handlers RouteHandlers) {
	var authorizer ports.AuthorizerServiceInterface
	if handlers.Server != nil && handlers.Server.ScrollHandler != nil {
		authorizer = handlers.Server.ScrollHandler.authorizer
	}
	app.Use(cors.New(cors.Config{
		AllowOrigins:     "https://app.druid.gg,http://localhost:3000,http://127.0.0.1:3000",
		AllowMethods:     "GET,POST,PUT,DELETE,PATCH,OPTIONS,HEAD,PROPFIND,MOVE,MKCOL,COPY",
		AllowHeaders:     "Origin,Content-Type,Accept,Authorization,X-Requested-With,Cache-Control,DNT,Keep-Alive,User-Agent,If-Modified-Since,Depth,Destination,Overwrite,If,Lock-Token,Timeout,Dav",
		AllowCredentials: true,
		ExposeHeaders:    "Druid-Version",
	}))
	app.Get("/health", handlers.Server.GetHealthAuth)
	app.Get("/.well-known/jwks.json", RuntimeJWKS(authorizer))
	app.Get("/:id/ws/v1/serve/:console", websocket.New(handlers.Websocket.AttachScrollConsole))
	if handlers.Server != nil && handlers.Server.ScrollHandler != nil {
		h := handlers.Server.ScrollHandler
		app.All("/:id/mcp", commandmcp.NewHandler(h.supervisor))
		app.Get("/:id/api/v1/secrets", h.requireDeploymentOwnerToken, h.getOwnerDeploymentSecretMetadata)
		app.Put("/:id/api/v1/secrets", h.requireDeploymentOwnerToken, h.replaceOwnerDeploymentSecrets)
		app.Get("/:id/api/v1/commands", h.GetDaemonCommands)
		app.Post("/:id/api/v1/commands", h.CreateDaemonCommand)
		app.Get("/:id/api/v1/commands/:command/wait", h.WaitDaemonCommand)
		app.Get("/:id/api/v1/consoles/:console/logs", h.ReadDaemonLogs)
		app.Post("/:id/api/v1/consoles/:console/logs/search", h.SearchDaemonLogs)
		app.Post("/:id/api/v1/consoles/:console/stdin", h.WriteDaemonStdin)
		app.Get("/:id/api/v1/status", h.GetDaemonStatus)
		app.Get("/:id/api/v1/queue", h.ownerOrWorkload(h.GetWorkloadQueue), h.PublicAuth, h.GetDaemonQueue)
		app.Post("/:id/api/v1/command", h.ownerOrWorkload(h.RunWorkloadCommand), h.PublicAuth, h.RunDaemonCommand)
		app.Delete("/:id/api/v1/scroll/commands/:command", h.ownerOrWorkload(h.RemoveWorkloadCommand), h.PublicAuth, h.RemoveDaemonCommand)
		app.Post("/:id/api/v1/ui/packages/:scope/publish", h.ownerOrWorkload(h.PublishWorkloadUIPackage), h.PublicAuth, h.PublishDaemonUIPackage)
		app.Use("/:id", handlers.Server.PublicAuth)
	}
	app.Get("/:id/api/v1/health", handlers.Server.GetHealthAuth)
	app.Get("/:id/api/v1/token", handlers.Server.CreateDaemonToken)
	app.Get("/:id/api/v1/scroll", handlers.Server.GetDaemonScroll)
	app.Get("/:id/api/v1/release", func(c *fiber.Ctx) error { return handlers.Server.GetInstalledRelease(c, c.Params("id")) })
	app.Post("/:id/api/v1/update", func(c *fiber.Ctx) error { return handlers.Server.UpdateScroll(c, c.Params("id")) })
	app.Put("/:id/api/v1/scroll/commands/:command", handlers.Server.AddDaemonCommand)
	app.Get("/:id/api/v1/consoles", handlers.Server.GetDaemonConsoles)
	app.Get("/:id/api/v1/ports", handlers.Server.GetDaemonPorts)
	app.Get("/:id/api/v1/ui/packages", handlers.Server.GetDaemonUIPackages)
}
