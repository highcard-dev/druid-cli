package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/highcard-dev/druid-cli/internal/operatorapi"
	"github.com/spf13/cobra"
)

const apiResponseLimit = 8 * 1024 * 1024

type operatorGET func(*operatorapi.Client, context.Context, operatorapi.DeploymentID, ...operatorapi.RequestEditorFn) (*http.Response, error)

func registerOperatorCommands(root *cobra.Command) {
	var address string
	root.PersistentFlags().StringVar(&address, "operator-url", defaultOperator(platformURL()),
		"Operator public runtime API base URL (or DRUID_OPERATOR_URL)")
	deployment := resourceScope("deployment", "Manage a specific deployment")
	checkScope := deployment.PersistentPreRunE
	deployment.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if !cmd.Flags().Changed("operator-url") {
			platform, err := cmd.Flags().GetString("platform-url")
			if err != nil {
				return err
			}
			address = defaultOperator(platform)
		}
		return checkScope(cmd, args)
	}
	deployment.AddCommand(newUpdateCommand(&address))

	get := func(use, description string, request operatorGET) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: description,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				client, err := newOperatorClient(address, resourceID(cmd))
				if err != nil {
					return err
				}
				response, err := request(client, cmd.Context(), resourceID(cmd))
				return writeAPIJSON(cmd.OutOrStdout(), response, err)
			},
		}
	}
	deployment.AddCommand(
		get("health", "Show deployment runtime health", (*operatorapi.Client).GetHealth),
		get("inspect", "Show the deployment's parsed Scroll", (*operatorapi.Client).GetScroll),
		get("release", "Show the deployment's installed Scroll revision", (*operatorapi.Client).GetRelease),
		get("queue", "Show the deployment's command queue", (*operatorapi.Client).GetQueue),
		get("ports", "Show the deployment's runtime ports", (*operatorapi.Client).GetPorts),
	)

	var wait bool
	run := &cobra.Command{
		Use:   "run <command>",
		Short: "Run a command declared by the deployment's Scroll",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newOperatorClient(address, resourceID(cmd))
			if err != nil {
				return err
			}
			response, err := client.RunCommand(cmd.Context(), resourceID(cmd), operatorapi.RunCommandInput{
				Command: args[0],
				Sync:    wait,
			})
			if err != nil {
				return err
			}
			defer response.Body.Close()
			return checkAPIResponse(response)
		},
	}
	run.Flags().BoolVar(&wait, "wait", false, "Wait for the command to finish")
	deployment.AddCommand(run, newBackupCommand())

	console := &cobra.Command{Use: "console", Short: "Inspect deployment consoles"}
	logs := &cobra.Command{
		Use:   "logs <console>",
		Short: "Stream output from a deployment console",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newOperatorClient(address, resourceID(cmd))
			if err != nil {
				return err
			}
			return streamConsole(cmd.Context(), cmd.OutOrStdout(), client, address, resourceID(cmd), args[0])
		},
	}
	console.AddCommand(get("list", "List deployment consoles", (*operatorapi.Client).GetConsoles), logs)
	deployment.AddCommand(console)

	var build bool
	deploymentUI := &cobra.Command{Use: "ui", Short: "Publish a deployment's UI from its cluster"}
	publish := &cobra.Command{Use: "publish <app-id>", Short: "Run the CLI publisher in the deployment", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := newOperatorClient(address, resourceID(cmd))
		if err != nil {
			return err
		}
		response, err := client.PublishDeploymentApp(cmd.Context(), resourceID(cmd), args[0], operatorapi.PublishDeploymentAppJSONRequestBody{WithBuild: &build})
		return writeAPIJSON(cmd.OutOrStdout(), response, err)
	}}
	publish.Flags().BoolVar(&build, "build", false, "Run the Scroll UI build command first")
	deploymentUI.AddCommand(publish)
	deployment.AddCommand(deploymentUI)
	registerPlatformCommands(root, deployment)
	root.AddCommand(deployment)
}

func newOperatorClient(address, deployment string) (*operatorapi.Client, error) {
	if deployment == "" || deployment == "." || deployment == ".." || strings.ContainsAny(deployment, "/\\%?#") {
		return nil, errors.New("expected one deployment ID")
	}
	if err := validateHTTPURL(address); err != nil {
		return nil, fmt.Errorf("set --operator-url or DRUID_OPERATOR_URL: %w", err)
	}
	token, err := druidBearerToken()
	if err != nil {
		return nil, err
	}
	return operatorapi.NewClient(address, operatorapi.WithHTTPClient(newAPIHTTPClient(30*time.Minute)),
		operatorapi.WithRequestEditorFn(bearerAuthorization(token)))
}

func streamConsole(ctx context.Context, out io.Writer, client *operatorapi.Client, address, deployment, console string) error {
	if console == "" || console == "." || console == ".." || strings.ContainsAny(console, "/\\") {
		return errors.New("expected one console ID")
	}
	response, err := client.GetConsoleToken(ctx, deployment)
	if err != nil {
		return fmt.Errorf("request console token: %w", err)
	}
	defer response.Body.Close()
	if err := checkAPIResponse(response); err != nil {
		return err
	}
	var credentials struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, apiResponseLimit)).Decode(&credentials); err != nil {
		return fmt.Errorf("read console token: %w", err)
	}
	if credentials.Token == "" {
		return errors.New("Operator returned an empty console token")
	}
	base, err := url.Parse(address)
	if err != nil {
		return err
	}
	endpoint := base.JoinPath(url.PathEscape(deployment), "ws", "v1", "serve", url.PathEscape(console))
	endpoint.Scheme = "ws"
	if base.Scheme == "https" {
		endpoint.Scheme = "wss"
	}
	query := endpoint.Query()
	query.Set("token", credentials.Token)
	endpoint.RawQuery = query.Encode()

	connection, upgrade, err := websocket.DefaultDialer.DialContext(ctx, endpoint.String(), nil)
	if err != nil {
		if upgrade != nil {
			upgrade.Body.Close()
			return fmt.Errorf("connect to console: Operator returned %s", upgrade.Status)
		}
		return errors.New("could not connect to the Operator console")
	}
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	for {
		_, message, err := connection.ReadMessage()
		if err != nil {
			if ctx.Err() != nil || websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				return nil
			}
			return fmt.Errorf("read console: %w", err)
		}
		if _, err := out.Write(message); err != nil {
			return err
		}
	}
}

func bearerAuthorization(token string) func(context.Context, *http.Request) error {
	return func(_ context.Context, request *http.Request) error {
		request.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

func newAPIHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func checkAPIResponse(response *http.Response) error {
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("API returned %s", response.Status)
	}
	return nil
}

func writeAPIJSON(out io.Writer, response *http.Response, requestError error) error {
	if requestError != nil {
		return requestError
	}
	defer response.Body.Close()
	if err := checkAPIResponse(response); err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, apiResponseLimit+1))
	if err != nil {
		return err
	}
	if len(body) > apiResponseLimit {
		return errors.New("API response exceeds 8 MiB")
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, bytes.TrimSpace(body), "", "  "); err != nil {
		return fmt.Errorf("invalid JSON from API: %w", err)
	}
	pretty.WriteByte('\n')
	_, err = pretty.WriteTo(out)
	return err
}

func defaultOperator(platform string) string {
	if value := os.Getenv("DRUID_OPERATOR_URL"); value != "" {
		return value
	}
	switch strings.TrimRight(platform, "/") {
	case "https://api-selfhosted.druid.gg":
		return "https://deployments.druid.gg"
	}
	return ""
}
