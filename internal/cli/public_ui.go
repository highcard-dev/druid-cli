package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/highcard-dev/druid-cli/internal/publishapi"
	"github.com/spf13/cobra"
)

func registerPublicUICommands(root *cobra.Command) {
	var address string
	ui := &cobra.Command{Use: "ui", Short: "Browse standalone public UI listings"}
	ui.PersistentFlags().StringVar(&address, "api-url", os.Getenv("DRUID_API_URL"), "Core API base URL (or DRUID_API_URL)")
	newClient := func() (*publishapi.Client, error) {
		if err := validateHTTPURL(address); err != nil {
			return nil, fmt.Errorf("set --api-url or DRUID_API_URL: %w", err)
		}
		return publishapi.NewClient(address, publishapi.WithHTTPClient(newAPIHTTPClient(30*time.Second)))
	}
	ui.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "List standalone public UIs",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				client, err := newClient()
				if err != nil {
					return err
				}
				response, err := client.GetPublicUis(cmd.Context())
				return writeAPIJSON(cmd.OutOrStdout(), response, err)
			},
		},
		&cobra.Command{
			Use:   "show <owner-id> <slug>",
			Short: "Show the published version of a standalone UI",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				client, err := newClient()
				if err != nil {
					return err
				}
				response, err := client.GetPublicUi(cmd.Context(), args[0], args[1])
				return writeAPIJSON(cmd.OutOrStdout(), response, err)
			},
		},
	)
	root.AddCommand(ui)
}
