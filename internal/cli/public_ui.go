package cli

import (
	"errors"
	"github.com/google/uuid"
	"github.com/highcard-dev/druid-cli/internal/publishapi"
	"github.com/spf13/cobra"
	"net/http"
	"os"
	"time"
)

func registerPublicUICommands(root *cobra.Command) {
	var address, name, description, deployment string
	var visible bool
	app := resourceScope("app", "Manage a specific Druid App")
	apps := &cobra.Command{Use: "apps", Short: "Create, list and discover Druid Apps"}
	baseURL := os.Getenv("DRUID_API_URL")
	if baseURL == "" {
		baseURL = platformURL() + "/core"
	}
	app.PersistentFlags().StringVar(&address, "api-url", baseURL, "Core API base URL")
	apps.PersistentFlags().StringVar(&address, "api-url", baseURL, "Core API base URL")
	apiCommand := func(use, description string, view responseView, argc int, authenticated bool, run func(*publishapi.Client, *cobra.Command, []string) (*http.Response, error)) *cobra.Command {
		return &cobra.Command{Use: use, Short: description, Args: cobra.ExactArgs(argc), RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateHTTPURL(address); err != nil {
				return err
			}
			opts := []publishapi.ClientOption{publishapi.WithHTTPClient(newAPIHTTPClient(30 * time.Second))}
			if authenticated {
				token, err := druidBearerToken()
				if err != nil {
					return err
				}
				opts = append(opts, publishapi.WithRequestEditorFn(bearerAuthorization(token)))
			}
			client, err := publishapi.NewClient(address, opts...)
			if err != nil {
				return err
			}
			resp, err := run(client, cmd, args)
			return writeAPIResult(cmd, view, resp, err)
		}}
	}
	appColumns := []tableColumn{{"NAME", "name"}, {"VISIBILITY", "public"}, {"APP ID", "id"}}
	create := apiCommand("create", "Create an App", responseView{title: "App created"}, 0, true, func(c *publishapi.Client, cmd *cobra.Command, _ []string) (*http.Response, error) {
		input := publishapi.CreateAppInput{Public: &visible, Description: &description}
		if name != "" {
			input.Name = &name
		}
		if deployment != "" {
			id, err := uuid.Parse(deployment)
			if err != nil {
				return nil, err
			}
			input.DeploymentId = &id
		}
		return c.CreateApp(cmd.Context(), input)
	})
	create.Flags().StringVar(&name, "name", "", "App name")
	create.Flags().StringVar(&description, "description", "", "App description")
	create.Flags().StringVar(&deployment, "deployment", "", "Linked deployment ID")
	create.Flags().BoolVar(&visible, "public", false, "List the published App in Explore")
	apps.AddCommand(create,
		apiCommand("list", "List your Apps", responseView{title: "Your Apps", columns: appColumns}, 0, true, func(c *publishapi.Client, cmd *cobra.Command, _ []string) (*http.Response, error) {
			return c.ListMyApps(cmd.Context())
		}),
		apiCommand("explore", "List published public Apps", responseView{title: "Explore Apps", columns: appColumns}, 0, false, func(c *publishapi.Client, cmd *cobra.Command, _ []string) (*http.Response, error) {
			return c.ExploreApps(cmd.Context())
		}))
	app.AddCommand(newPublishCommand(),
		apiCommand("show", "Show an App and its active bundle", responseView{title: "App details"}, 0, true, func(c *publishapi.Client, cmd *cobra.Command, _ []string) (*http.Response, error) {
			return c.GetApp(cmd.Context(), resourceID(cmd))
		}),
		apiCommand("visibility <public|private>", "Change an App's visibility", responseView{title: "App visibility updated"}, 1, true, func(c *publishapi.Client, cmd *cobra.Command, args []string) (*http.Response, error) {
			if args[0] != "public" && args[0] != "private" {
				return nil, errors.New("visibility must be public or private")
			}
			visible := args[0] == "public"
			return c.UpdateAppVisibility(cmd.Context(), resourceID(cmd), publishapi.EditAppInput{Public: &visible})
		}))
	root.AddCommand(app, apps)
}
