package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitRejectsNonemptyDirectoryBeforeDownload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "package.json")
	if err := os.WriteFile(path, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := newInitCommand()
	cmd.SetArgs([]string{dir, "--yes", "--no-install"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "must be empty") {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{}" {
		t.Fatal("existing project was modified")
	}
	if err := renamePackage(dir, "My App"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "my-app") {
		t.Fatal(string(data))
	}
}
