package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestTextResponses(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		view        responseView
		want        []string
	}{
		{
			name: "deployment table", input: `[{"name":"Survival","status":"running","id":"server-a"},{"name":"Creative","status":"locked","id":"server-b"}]`,
			view: responseView{title: "Deployments", columns: []tableColumn{{"NAME", "name"}, {"STATUS", "status"}, {"DEPLOYMENT ID", "id"}}},
			want: []string{"◆  Deployments  2 results", "NAME", "STATUS", "DEPLOYMENT ID", "Survival", "running", "server-a", "Creative", "locked", "server-b"},
		},
		{
			name: "empty list", input: `[]`,
			view: responseView{title: "Your Apps"},
			want: []string{"◆  Your Apps  0 results", "No results"},
		},
		{
			name: "nested details", input: `{"readiness":{"ready":true,"ports":[25565]},"message":"warm\u001b[0m\nworld"}`,
			view: responseView{title: "Runtime health"},
			want: []string{"◆  Runtime health", "Readiness", "Ready  Yes", "Ports", "•  25565", "warm�[0m↵world"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			var stdout bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetContext(t.Context())
			if err := tc.view.write(cmd, []byte(tc.input)); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("missing %q in %q", want, stdout.String())
				}
			}
			if strings.ContainsRune(stdout.String(), '\x1b') {
				t.Errorf("redirected output contains an ANSI escape: %q", stdout.String())
			}
		})
	}
}

func TestExplicitTextFormatsBareValueWhenRedirected(t *testing.T) {
	cmd := &cobra.Command{RunE: func(cmd *cobra.Command, _ []string) error {
		return valueResult(cmd, "Deployment summoned", "id", "game")
	}}
	configureOutput(cmd)
	cmd.SetArgs([]string{"--output", "text"})
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if want := "  ✓  Deployment summoned\n\n     ID  game\n"; stdout.String() != want {
		t.Fatalf("got %q, want %q", stdout.String(), want)
	}
}
