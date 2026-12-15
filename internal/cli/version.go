package cli

import (
	constants "github.com/highcard-dev/druid-cli/internal"
	"github.com/spf13/cobra"
)

var VersionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print cli version",
	Long:  `This command prints the version of the cli.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return successResult(cmd, "Druid CLI", map[string]any{"version": constants.Version})
	},
}

func init() {
	RootCmd.AddCommand(VersionCmd)
}
