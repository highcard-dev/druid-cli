// Package mcpconfig discovers clients without invoking them. It only creates
// new workspace files and never edits a user's global configuration.
package mcpconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const endpoint = "https://api-selfhosted.druid.gg/mcp"

type Client struct {
	ID, Name, Project  string
	executable, marker string
	globals            []string
}

func Clients() []Client {
	home, _ := os.UserHomeDir()
	config, _ := os.UserConfigDir()
	envDir := func(key, fallback string) string {
		if d := os.Getenv(key); d != "" {
			return d
		}
		return filepath.Join(home, fallback)
	}
	codex := envDir("CODEX_HOME", ".codex")
	copilot := envDir("COPILOT_HOME", ".copilot")
	code := filepath.Join(config, "Code", "User")
	if runtime.GOOS == "windows" && os.Getenv("APPDATA") != "" {
		code = filepath.Join(os.Getenv("APPDATA"), "Code", "User")
	}
	return []Client{
		{"codex", "Codex", ".codex/config.toml", "codex", codex, []string{filepath.Join(codex, "config.toml")}},
		{"claude", "Claude Code", ".mcp.json", "claude", envDir("CLAUDE_CONFIG_DIR", ".claude"), []string{filepath.Join(home, ".claude.json")}},
		{"copilot", "GitHub Copilot CLI", ".mcp.json", "copilot", copilot, []string{filepath.Join(copilot, "mcp-config.json")}},
		{"cursor", "Cursor", ".cursor/mcp.json", "cursor", filepath.Join(home, ".cursor"), []string{filepath.Join(home, ".cursor/mcp.json")}},
		{"vscode", "VS Code", ".vscode/mcp.json", "code", code, []string{filepath.Join(code, "mcp.json")}},
		{"antigravity", "Antigravity", ".agents/mcp_config.json", "agy", filepath.Join(home, ".gemini/antigravity"), []string{filepath.Join(home, ".gemini/config/mcp_config.json"), filepath.Join(home, ".gemini/antigravity/mcp_config.json")}},
	}
}

func (c Client) Detected() bool {
	if _, err := exec.LookPath(c.executable); err == nil {
		return true
	}
	for _, path := range append([]string{c.marker}, c.globals...) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func Select(value string) ([]Client, error) {
	var selected []Client
	if value == "" {
		return nil, nil
	}
	for _, id := range strings.Split(value, ",") {
		found := false
		for _, c := range Clients() {
			if id == "all" || id == c.ID || id == "auto" && c.Detected() {
				selected = append(selected, c)
				found = true
			}
		}
		if !found && id != "auto" {
			return nil, fmt.Errorf("unknown MCP client %q", id)
		}
	}
	return selected, nil
}

func hasDruid(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var config map[string]any
	if filepath.Ext(path) == ".toml" {
		err = toml.Unmarshal(data, &config)
	} else {
		err = json.Unmarshal(data, &config)
	}
	if err != nil {
		return false, fmt.Errorf("cannot safely inspect %s", path)
	}
	for _, key := range []string{"mcp_servers", "mcpServers", "servers"} {
		servers, _ := config[key].(map[string]any)
		for name, entry := range servers {
			if strings.EqualFold(name, "druid") {
				return true, nil
			}
			fields, _ := entry.(map[string]any)
			for _, k := range []string{"url", "serverUrl"} {
				if url, ok := fields[k].(string); ok && strings.Split(url, "?")[0] == endpoint {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func (c Client) encode(url string) ([]byte, error) {
	if c.ID == "codex" {
		return toml.Marshal(map[string]any{"mcp_servers": map[string]any{"druid": map[string]string{"url": url}}})
	}
	key := "mcpServers"
	entry := map[string]string{"type": "http", "url": url}
	switch c.ID {
	case "vscode":
		key = "servers"
	case "cursor":
		entry = map[string]string{"url": url}
	case "antigravity":
		entry = map[string]string{"serverUrl": url}
	}
	return json.MarshalIndent(map[string]any{key: map[string]any{"druid": entry}}, "", "  ")
}

func Configure(dir string, selected []Client, auth string, out io.Writer) {
	url := endpoint
	if auth == "oauth" {
		url += "?login"
	}
	seen := map[string]bool{}
	for _, c := range selected {
		if seen[c.Project] {
			continue
		}
		seen[c.Project] = true
		// Claude and Copilot share a project file. Check both before shadowing either.
		var err error
		for _, other := range Clients() {
			if other.Project != c.Project {
				continue
			}
			for _, path := range other.globals {
				var exists bool
				exists, err = hasDruid(path)
				if exists {
					err = fmt.Errorf("preserving Druid access in %s", path)
				}
				if err != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		if err == nil {
			err = c.create(dir, url)
		}
		if err != nil {
			fmt.Fprintf(out, "Skipped %s: %v\n", c.Project, err)
			continue
		}
		fmt.Fprintf(out, "Configured %s (%s). Reopen the project and approve the connection if prompted.\n", c.Project, auth)
	}
}

func (c Client) create(dir, url string) error {
	data, err := c.encode(url)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, c.Project)
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
