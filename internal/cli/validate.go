package cli

import (
	"fmt"
	"os"

	spec "github.com/highcard-dev/scroll"

	"github.com/spf13/cobra"
)

var strict bool

var ValidateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Validates the scroll file",
	Long:  `This command validates the scroll file to ensure it meets the required criteria.`,
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		scrollDir := currentWorkingDir()
		if len(args) > 0 {
			scrollDir = args[0]
		}

		scroll, err := spec.New().Load(scrollDir)

		if err != nil {
			return fmt.Errorf("failed to load scroll: %w", err)
		}

		diagnostics := spec.New().Validate(scroll)
		if strict {
			root, err := os.OpenRoot(scrollDir)
			if err != nil {
				return err
			}
			defer root.Close()
			plan, err := spec.New().Plan(cmd.Context(), scroll, root.FS(), spec.PlanOptions{Strict: true})
			if err != nil {
				return err
			}
			diagnostics = plan.Diagnostics
			for _, l := range plan.Layers {
				fmt.Printf("%s (%d bytes)\n", l.Path, l.Size)
				for _, file := range l.Files {
					if file.Mode.IsRegular() {
						fmt.Printf("  %s (%d bytes)\n", file.Path, file.Size)
					}
				}
			}
			fmt.Printf("%d layers, %d files, %d bytes\n", len(plan.Layers), plan.FileCount, plan.TotalBytes)
		}
		for _, d := range diagnostics {
			if d.Severity == spec.Warning {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s: %s %s\n", d.Path, d.Message, d.Hint)
			}
		}
		if err := diagnostics.Err(); err != nil {
			return fmt.Errorf("failed to validate scroll: %w", err)
		}

		for _, p := range scroll.Ports {
			if path, public := p.MCPEndpoint(); path != "" {
				access := "owner-only"
				if p.Internal {
					access = "internal"
				} else if public {
					access = "anonymous POST"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "MCP %s %s :%d%s (%s)\n", p.Name, p.Transport(), p.Port, path, access)
			}
		}
		fmt.Println("Scroll validated successfully.")
		return nil
	},
}

func init() {
	RootCmd.AddCommand(ValidateCmd)
	ValidateCmd.Flags().BoolVar(&strict, "strict", false, "Enable strict validation mode")
}
