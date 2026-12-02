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
	app := &cobra.Command{Use: "app", Short: "Create, publish and discover Druid Apps"}
	baseURL := os.Getenv("DRUID_API_URL")
	if baseURL == "" {
		baseURL = "https://api.druid.gg/core"
	}
	app.PersistentFlags().StringVar(&address, "api-url", baseURL, "Core API base URL")
	apiCommand := func(use, description string, argc int, authenticated bool, run func(*publishapi.Client, *cobra.Command, []string) (*http.Response, error)) *cobra.Command {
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
			return writeAPIJSON(cmd.OutOrStdout(), resp, err)
		}}
	}
	create := apiCommand("create", "Create an App", 0, true, func(c *publishapi.Client, cmd *cobra.Command, _ []string) (*http.Response, error) {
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
	app.AddCommand(create, newPublishCommand(),
		apiCommand("list", "List your Apps", 0, true, func(c *publishapi.Client, cmd *cobra.Command, _ []string) (*http.Response, error) {
			return c.ListMyApps(cmd.Context())
		}),
		apiCommand("explore", "List published public Apps", 0, false, func(c *publishapi.Client, cmd *cobra.Command, _ []string) (*http.Response, error) {
			return c.ExploreApps(cmd.Context())
		}),
		apiCommand("show <app-id>", "Show an App and its active bundle", 1, true, func(c *publishapi.Client, cmd *cobra.Command, args []string) (*http.Response, error) {
			return c.GetApp(cmd.Context(), args[0])
		}),
		apiCommand("visibility <app-id> <public|private>", "Change an App's visibility", 2, true, func(c *publishapi.Client, cmd *cobra.Command, args []string) (*http.Response, error) {
			if args[1] != "public" && args[1] != "private" {
				return nil, errors.New("visibility must be public or private")
			}
			return c.UpdateAppVisibility(cmd.Context(), args[0], publishapi.AppVisibility{Public: args[1] == "public"})
		}))
	publish := newPublishCommand()
	publish.Flags().String("api-url", baseURL, "Core API base URL")
	root.AddCommand(app, publish)
}
