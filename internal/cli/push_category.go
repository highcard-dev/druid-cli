package cli

import (
	"github.com/spf13/cobra"
)

var pushCategoryNamePattern string

var PushCategoryCommand = &cobra.Command{
	Use:   "category",
	Short: "Push locale markdown files (e.g. de-DE.md) from a scroll directory as separate OCI layers.",
	Args:  cobra.RangeArgs(2, 3),
	RunE: func(cmd *cobra.Command, args []string) error {
		repo := args[0]
		category := args[1]
		scrollDir := currentWorkingDir()
		if len(args) == 3 {
			scrollDir = args[2]
		}

		showProgress(cmd, "Pushing category", category)

		ociClient := registryClientFor("push")
		if pushDisableTarReproducible {
			ociClient.DisableTarReproducible()
		}

		descriptor, err := ociClient.PushCategory(scrollDir, repo, category)

		if err != nil {
			return err
		}

		return successResult(cmd, "Category pushed", map[string]any{"category": category, "digest": descriptor.Digest.String(), "repository": repo})
	},
}

func init() {
	PushCommand.AddCommand(PushCategoryCommand)
	PushCategoryCommand.Flags().StringVar(&pushCategoryNamePattern, "match", "", "Regexp matching file basenames to push (default: locale markdown like de-DE.md)")
}
