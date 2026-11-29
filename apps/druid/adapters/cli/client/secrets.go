package client

import "github.com/spf13/cobra"

var SecretsCommand = &cobra.Command{
	Use:   "secrets",
	Short: "Manage deployment secret overrides",
}

var SecretsReplaceCommand = &cobra.Command{
	Use:     "replace <id>",
	Short:   "Replace secret overrides with a JSON object from stdin",
	Example: "  druid secrets replace my-scroll < secrets.json",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		daemon, err := runtimeDaemonClient()
		if err != nil {
			return err
		}
		return daemon.ReplaceDeploymentSecrets(cmd.Context(), args[0], cmd.InOrStdin())
	},
}
