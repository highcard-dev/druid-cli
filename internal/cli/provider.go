package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/highcard-dev/druid-cli/internal/publishapi"
	"github.com/spf13/cobra"
)

func newProviderPlatformCommand() *cobra.Command {
	platform := &cobra.Command{Use: "platform", Short: "Run scoped Druid platform operations", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() }}
	var name, operation string
	create := &cobra.Command{Use: "create-provider", Short: "Create an unlisted provider App from a dedicated app:create job", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if os.Getenv("DRUID_TOKEN_FILE") == "" || os.Getenv("DRUID_APP_ID") != "" {
			return errors.New("expected a dedicated app:create job without an App target")
		}
		base := os.Getenv("DRUID_API_URL")
		if err := validateHTTPURL(base); err != nil {
			return err
		}
		op, err := uuid.Parse(operation)
		if err != nil || op == uuid.Nil || strings.TrimSpace(name) == "" || len([]rune(name)) > 128 {
			return errors.New("expected an operation UUID and a provider name of 1–128 characters")
		}
		token, err := druidBearerToken()
		if err != nil {
			return err
		}
		api, err := publishapi.NewClient(base, publishapi.WithHTTPClient(newAPIHTTPClient(15*time.Second)), publishapi.WithRequestEditorFn(bearerAuthorization(token)))
		if err != nil {
			return err
		}
		response, err := api.CreateProviderApp(cmd.Context(), publishapi.CreateProviderInput{Name: strings.TrimSpace(name), OperationId: op})
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if err := checkAPIResponse(response); err != nil {
			return err
		}
		var app struct {
			ID uuid.UUID `json:"id"`
		}
		if err := json.NewDecoder(io.LimitReader(response.Body, apiResponseLimit)).Decode(&app); err != nil || app.ID == uuid.Nil {
			return errors.New("invalid provider App response")
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), app.ID)
		return err
	}}
	create.Flags().StringVar(&operation, "operation", "", "Stable UUID reused across retries")
	create.Flags().StringVar(&name, "name", "", "Provider App name")
	platform.AddCommand(create)
	return platform
}
