package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

type resourceIDKey struct{}

func resourceID(cmd *cobra.Command) string {
	id, _ := cmd.Context().Value(resourceIDKey{}).(string)
	return id
}

func resourceScope(name, description string) *cobra.Command {
	return &cobra.Command{
		Use: name, Short: description, Args: cobra.NoArgs,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateOutput(cmd); err != nil {
				return err
			}
			if resourceID(cmd) == "" && cmd.Name() != name {
				return fmt.Errorf("%s ID is required", name)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if resourceID(cmd) != "" {
				return fmt.Errorf("specify an action after the %s ID", name)
			}
			return cmd.Help()
		},
	}
}

func configureScopeHelp(root *cobra.Command) {
	cobra.AddTemplateFunc("resourceUsage", func(line string) string {
		for _, name := range []string{"deployment", "app"} {
			prefix := root.Name() + " " + name
			if line == prefix || strings.HasPrefix(line, prefix+" ") {
				return prefix + " <id>" + strings.TrimPrefix(line, prefix)
			}
		}
		return line
	})
	cobra.AddTemplateFunc("usageHeading", func(cmd *cobra.Command, title string) string {
		return styledOutput(cmd.OutOrStdout()).paint("1;36", title)
	})
	template := strings.ReplaceAll(root.UsageTemplate(), "{{.UseLine}}", "{{resourceUsage .UseLine}}")
	for _, title := range []string{"Usage:", "Examples:", "Available Commands:", "Global Flags:", "Flags:"} {
		heading := fmt.Sprintf("{{usageHeading . %q}}", title)
		if title == "Usage:" {
			template = strings.Replace(template, title, heading, 1)
		} else {
			template = strings.ReplaceAll(template, "\n"+title, "\n"+heading)
		}
	}
	root.SetUsageTemplate(template)
}

func Execute(ctx context.Context, args []string) error {
	err := executeScoped(ctx, RootCmd, args)
	if err != nil {
		style := styledOutput(RootCmd.ErrOrStderr())
		fmt.Fprintf(style, "  %s  %s\n", style.paint("1;31", "Error"), terminalText(err.Error()))
	}
	return err
}

// Remove the resource ID before Cobra selects the command. The action and
// its flags still use Cobra's normal parser and completion.
func executeScoped(ctx context.Context, root *cobra.Command, args []string) error {
	completing := len(args) > 0 && (args[0] == "__complete" || args[0] == "__completeNoDesc")
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if i == 0 && (completing || arg == "help") {
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name, _, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
			if flag := root.PersistentFlags().Lookup(name); flag != nil && !inline && flag.NoOptDefVal == "" {
				i++
			}
			continue
		}
		if arg == "deployment" || arg == "app" {
			if completing && len(args) == i+2 && !strings.HasPrefix(args[i+1], "-") {
				fmt.Fprintf(root.OutOrStdout(), ":%d\n", cobra.ShellCompDirectiveNoFileComp)
				return nil
			}
			if i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
				ctx = context.WithValue(ctx, resourceIDKey{}, args[i+1])
				args = append(append([]string{}, args[:i+1]...), args[i+2:]...)
			}
		}
		break
	}
	root.SetArgs(args)
	return root.ExecuteContext(ctx)
}
