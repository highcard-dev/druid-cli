package cli

import "testing"

func TestRootExposesOnlySupportedClientCommands(t *testing.T) {
	for _, name := range []string{"pull", "push", "login", "validate", "publish", "health", "inspect", "release", "queue", "ports", "run", "console", "ui"} {
		cmd, _, err := RootCmd.Find([]string{name})
		if err != nil || cmd == nil || cmd.Name() != name {
			t.Fatalf("druid should expose %q", name)
		}
	}
	for _, name := range []string{"daemon", "worker", "create", "delete", "update", "start", "stop"} {
		cmd, _, _ := RootCmd.Find([]string{name})
		if cmd != nil && cmd.Name() == name {
			t.Fatalf("druid must not expose %q", name)
		}
	}
}
