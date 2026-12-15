package cli

import (
	"bytes"
	"context"
	"github.com/spf13/cobra"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrictMCPPackage(t *testing.T) {
	old := strict
	strict = true
	defer func() { strict = old }()
	dir := t.TempDir()
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var out bytes.Buffer
	cmd.SetOut(&out)
	for _, tc := range []struct{ ports, match string }{
		{"- {name: tools, port: 8100, protocol: mcp, publicRoutes: [{method: GET, path: {type: Exact, value: /health}}]}", "MCP tools http :8100/mcp (owner-only)"},
		{"- {name: tools, port: 8100, protocol: mcp, mcpPath: /rpc, publicRoutes: [{path: {type: PathPrefix, value: /}}]}", "/rpc (anonymous POST)"},
		{"- {name: tools, port: 8100, protocol: mcp, internal: true}", "/mcp (internal)"},
		{"- {name: tools, protocol: mcp}", ""},
		{"- {name: tools, port: 8100, protocol: mcp, mcpPath: /../x}", ""},
		{"- {name: tools, port: 8100, protocol: http, mcpPath: /rpc}", ""},
	} {
		out.Reset()
		data := "name: demo\ndesc: demo\nversion: 1.0.0\napp_version: '1'\ncommands: {start: {procedures: [{image: alpine, command: [echo]}]}}\nports:\n" + tc.ports + "\n"
		if err := os.WriteFile(filepath.Join(dir, "scroll.yaml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		err := ValidateCmd.RunE(cmd, []string{dir})
		if (err == nil) != (tc.match != "") || !strings.Contains(out.String(), tc.match) {
			t.Errorf("%s: %v %q", tc.ports, err, out.String())
		}
	}
}
