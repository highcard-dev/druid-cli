package mcpconfig

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolate(t *testing.T) string {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(key, home)
	}
	for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "COPILOT_HOME", "PATH"} {
		t.Setenv(key, "")
	}
	return home
}

func TestConfigurations(t *testing.T) {
	isolate(t)
	clients, err := Select("all")
	if err != nil || len(clients) != 6 {
		t.Fatal(clients, err)
	}
	for _, auth := range []string{"anonymous", "oauth"} {
		dir := t.TempDir()
		Configure(dir, clients, auth, io.Discard)
		for _, c := range clients {
			path := filepath.Join(dir, c.Project)
			data, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(data), endpoint) || strings.Contains(string(data), "?login") != (auth == "oauth") {
				t.Fatalf("%s %s %v", path, data, err)
			}
			if found, err := hasDruid(path); err != nil || !found {
				t.Fatal(path, err)
			}
			if c.ID == "antigravity" && !strings.Contains(string(data), "serverUrl") {
				t.Fatal(string(data))
			}
			if c.ID == "vscode" && !strings.Contains(string(data), "\"servers\"") {
				t.Fatal(string(data))
			}
		}
	}
}

func TestDetectionPreservesGlobalAndProjectAccess(t *testing.T) {
	home := isolate(t)
	t.Setenv("CODEX_HOME", home)
	global := filepath.Join(home, "config.toml")
	existing := "[mcp_servers.account]\nurl = '" + endpoint + "?login'\n"
	if err := os.WriteFile(global, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	clients, err := Select("auto")
	if err != nil || len(clients) != 1 || clients[0].ID != "codex" {
		t.Fatal(clients, err)
	}
	dir := t.TempDir()
	Configure(dir, clients, "anonymous", io.Discard)
	if data, _ := os.ReadFile(global); string(data) != existing {
		t.Fatal("modified global")
	}
	if files, _ := os.ReadDir(dir); len(files) > 0 {
		t.Fatal("shadowed global")
	}
	path := filepath.Join(dir, ".mcp.json")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	clients, _ = Select("claude,copilot")
	Configure(dir, clients, "anonymous", io.Discard)
	if data, _ := os.ReadFile(path); string(data) != "existing" {
		t.Fatal("overwrote project config")
	}
	if _, err := Select("bogus"); err == nil {
		t.Fatal("unknown client accepted")
	}
}
