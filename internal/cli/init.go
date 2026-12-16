package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"charm.land/huh/v2"
	"github.com/highcard-dev/druid-cli/internal/mcpconfig"
	"github.com/highcard-dev/druid-cli/internal/templates"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type initOptions struct {
	dir, template, clients, auth string
	yes, noInstall, noMCP        bool
}

func init() {
	RootCmd.AddCommand(newInitCommand(), newTemplatesCommand())
}

func newInitCommand() *cobra.Command {
	o := initOptions{}
	cmd := &cobra.Command{
		Use: "init [directory]", Short: "Create a project from a Druid template",
		Example: "  druid init\n  druid init my-game --template game --yes\n  druid init demo --template starter --mcp codex --mcp-auth oauth",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				o.dir = args[0]
			}
			if !o.yes && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
				if err := o.wizard(cmd); err != nil {
					return err
				}
			}
			if strings.TrimSpace(o.dir) == "" {
				return fmt.Errorf("provide a project directory or . for an empty working directory")
			}
			if o.noMCP {
				o.clients = ""
			}
			if o.auth != "anonymous" && o.auth != "oauth" {
				return fmt.Errorf("--mcp-auth must be anonymous or oauth")
			}
			clients, err := mcpconfig.Select(o.clients)
			if err != nil {
				return err
			}
			return o.materialize(cmd, clients, false)
		},
	}
	f := cmd.Flags()
	f.StringVarP(&o.template, "template", "t", "starter", "Example name[:tag] or OCI reference (default tag latest)")
	f.StringVar(&o.clients, "mcp", "auto", "auto, all, or comma-separated codex,claude,copilot,cursor,vscode,antigravity")
	f.StringVar(&o.auth, "mcp-auth", "anonymous", "anonymous or oauth for new project connections")
	f.BoolVar(&o.noMCP, "no-mcp", false, "Skip AI client setup")
	f.BoolVar(&o.noInstall, "no-install", false, "Skip npm install")
	f.BoolVarP(&o.yes, "yes", "y", false, "Use defaults for unanswered questions")
	cmd.MarkFlagsMutuallyExclusive("no-mcp", "mcp")
	cmd.MarkFlagsMutuallyExclusive("no-mcp", "mcp-auth")
	return cmd
}

func newTemplatesCommand() *cobra.Command {
	group := &cobra.Command{Use: "templates", Short: "Browse and download project templates"}
	group.AddCommand(&cobra.Command{Use: "list", Short: "List official examples", Args: cobra.NoArgs, Run: func(cmd *cobra.Command, _ []string) {
		for _, e := range templates.Examples {
			fmt.Fprintf(cmd.OutOrStdout(), "%-18s %s\n", e.Name, e.Description)
		}
	}}, &cobra.Command{Use: "pull <template> <directory>", Short: "Download unmodified source files", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return (initOptions{dir: args[1], template: args[0]}).materialize(cmd, nil, true)
	}})
	return group
}

func (o *initOptions) wizard(cmd *cobra.Command) error {
	var fields []huh.Field
	if !cmd.Flags().Changed("template") {
		var choices []huh.Option[string]
		for _, e := range templates.Examples {
			choices = append(choices, huh.NewOption(e.Name+"  ·  "+e.Description, e.Name))
		}
		fields = append(fields, huh.NewSelect[string]().Title("What would you like to build?").Options(choices...).Value(&o.template))
	}
	if o.dir == "" {
		fields = append(fields, huh.NewInput().Title("Project directory").Placeholder("my-app").Value(&o.dir).Validate(func(s string) error {
			if strings.TrimSpace(s) == "" {
				return errors.New("enter a directory")
			}
			return nil
		}))
	}
	var ids []string
	choose := !o.noMCP && !cmd.Flags().Changed("mcp")
	if choose {
		var options []huh.Option[string]
		for _, client := range mcpconfig.Clients() {
			label := client.Name
			if client.Detected() {
				label += "  ·  detected"
				ids = append(ids, client.ID)
			}
			options = append(options, huh.NewOption(label, client.ID))
		}
		fields = append(fields, huh.NewMultiSelect[string]().Title("Connect AI assistants").Description("Project only. Leave empty to skip.").Options(options...).Value(&ids))
	}
	if len(fields) > 0 {
		if err := huh.NewForm(huh.NewGroup(fields...).Title("Druid  /  New project")).RunWithContext(cmd.Context()); err != nil {
			return err
		}
	}
	if choose {
		o.clients = strings.Join(ids, ",")
	}
	fields = nil
	selected, err := mcpconfig.Select(o.clients)
	if err != nil {
		return err
	}
	if !o.noMCP && len(selected) > 0 && !cmd.Flags().Changed("mcp-auth") {
		fields = append(fields, huh.NewSelect[string]().Title("Druid connection").Options(huh.NewOption("Anonymous · no login", "anonymous"), huh.NewOption("Sign in with Druid when the agent connects", "oauth")).Value(&o.auth))
	}
	_, example, err := templates.Resolve(managedRegistryHost(), o.template)
	if err != nil {
		return err
	}
	install := !o.noInstall
	if example.Node && !o.noInstall {
		fields = append(fields, huh.NewConfirm().Title("Install npm dependencies?").Value(&install))
	}
	if len(fields) > 0 {
		if err := huh.NewForm(huh.NewGroup(fields...)).RunWithContext(cmd.Context()); err != nil {
			return err
		}
	}
	o.noInstall = !install
	return nil
}

func checkDestination(dir string) error {
	stat, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !stat.IsDir() {
		return fmt.Errorf("%s must be a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s must be empty", dir)
	}
	return nil
}

func (o initOptions) materialize(cmd *cobra.Command, clients []mcpconfig.Client, raw bool) error {
	dir, err := filepath.Abs(o.dir)
	if err != nil {
		return err
	}
	if err = checkDestination(dir); err != nil {
		return err
	}
	ref, example, err := templates.Resolve(managedRegistryHost(), o.template)
	if err != nil {
		return err
	}
	repo, err := registryClientFor("pull").GetRepo(ref.Registry + "/" + ref.Repository)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp("", "druid-init-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	cmd.PrintErrf("Downloading %s…\n", ref.String())
	// Strict Scroll packages exclude editor metadata. Keep it in the parent project.
	source := stage
	if !raw && example.Name != "" && !example.Node {
		source = filepath.Join(stage, "scroll")
		if err := os.Mkdir(source, 0755); err != nil {
			return err
		}
	}
	digest, err := templates.Download(cmd.Context(), repo, ref.Reference, source)
	if err != nil {
		return err
	}
	if !raw {
		if example.Node {
			if err = renamePackage(stage, filepath.Base(dir)); err != nil {
				return err
			}
		}
		mcpconfig.Configure(stage, clients, o.auth, cmd.ErrOrStderr())
	}
	if err = cmd.Context().Err(); err != nil {
		return err
	}
	if err = checkDestination(dir); err != nil {
		return err
	}
	// CopyFS refuses to replace an existing file, including in an empty cwd.
	if err = os.CopyFS(dir, os.DirFS(stage)); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Created %s from %s (%s)\n", o.dir, ref.String(), digest)
	if raw {
		return nil
	}
	if example.Name == "" {
		cmd.Println("Inspect this custom template before installing dependencies or running project scripts.")
		return nil
	}
	if !example.Node {
		cmd.Println("Next: run druid validate --strict ./scroll from the project directory.")
		return nil
	}
	if !o.noInstall {
		if err = installDependencies(cmd.Context(), cmd, dir); err != nil {
			return fmt.Errorf("project created, retry npm install inside %s: %w", dir, err)
		}
	} else {
		cmd.Println("Run npm install inside the project to install dependencies.")
	}
	cmd.Println("Next: in the project directory, run rustup target add wasm32-unknown-unknown, then npm run dev.")
	return nil
}

func installDependencies(ctx context.Context, cmd *cobra.Command, dir string) error {
	npm := exec.CommandContext(ctx, "npm", "install")
	npm.Dir = dir
	npm.Stdin, npm.Stdout, npm.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	return npm.Run()
}

func renamePackage(dir, name string) error {
	path := filepath.Join(dir, "package.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var pkg map[string]any
	if err = json.Unmarshal(data, &pkg); err != nil {
		return err
	}
	if pkg == nil {
		return errors.New("invalid package.json")
	}
	pkg["name"] = regexp.MustCompile("[^a-z0-9_-]+").ReplaceAllString(strings.ToLower(name), "-")
	data, err = json.MarshalIndent(pkg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0644)
}
