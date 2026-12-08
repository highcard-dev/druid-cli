package cli

import "testing"

func TestRootExposesOnlySupportedClientCommands(t *testing.T) {
	for _, name := range []string{"pull", "push", "login", "validate", "health", "inspect", "release", "update", "queue", "ports", "run", "console", "app"} {
		cmd, _, err := RootCmd.Find([]string{name})
		if err != nil || cmd == nil || cmd.Name() != name {
			t.Fatalf("druid should expose %q", name)
		}
	}
	for _, name := range []string{"daemon", "worker", "create", "delete", "start", "stop"} {
		cmd, _, _ := RootCmd.Find([]string{name})
		if cmd != nil && cmd.Name() == name {
			t.Fatalf("druid must not expose %q", name)
		}
	}
}
