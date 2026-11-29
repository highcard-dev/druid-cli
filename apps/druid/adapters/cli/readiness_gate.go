package cli

import (
	"encoding/json"
	"github.com/highcard-dev/daemon/internal/readiness"
	"github.com/spf13/cobra"
)

func init() {
	gate := &cobra.Command{Use: "readiness-gate", Hidden: true}
	gate.AddCommand(&cobra.Command{Use: "serve CONFIG", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		var c readiness.Config
		if err := json.Unmarshal([]byte(args[0]), &c); err != nil {
			return err
		}
		return readiness.Serve(cmd.Context(), c)
	}})
	gate.AddCommand(&cobra.Command{Use: "control", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return readiness.Control(cmd.InOrStdin(), cmd.OutOrStdout())
	}})
	gate.AddCommand(&cobra.Command{Use: "relay PROTOCOL HOST PORT", Args: cobra.ExactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
		return readiness.Relay(cmd.Context(), args[0], args[1], args[2])
	}})
	RootCmd.AddCommand(gate)
}
