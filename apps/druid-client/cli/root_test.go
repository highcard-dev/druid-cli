package cli

import "testing"

func TestRootExposesClientCommandsOnly(t *testing.T) {
	for _, name := range []string{"pull", "push", "login", "update", "publish"} {
		cmd, _, err := RootCmd.Find([]string{name})
		if err != nil || cmd == nil || cmd.Name() != name {
			t.Fatalf("client should expose %q", name)
		}
	}
	for _, name := range []string{"daemon", "worker"} {
		cmd, _, _ := RootCmd.Find([]string{name})
		if cmd != nil && cmd.Name() == name {
			t.Fatalf("client must not expose %q", name)
		}
	}
}

func TestRootCommandExposesDaemonTargets(t *testing.T) {
	for _, name := range []string{"daemon-url", "daemon-socket"} {
		if flag := RootCmd.PersistentFlags().Lookup(name); flag == nil {
			t.Fatalf("druid should expose --%s", name)
		}
	}
	if flag := RootCmd.PersistentFlags().Lookup("lo" + "cal"); flag != nil {
		t.Fatal("druid should not expose local direct execution")
	}
}

func TestRootCommandExposesLeanProcedureCommands(t *testing.T) {
	for _, args := range [][]string{
		{"procedure", "list"},
		{"procedure", "attach"},
	} {
		cmd, _, err := RootCmd.Find(args)
		if err != nil || cmd == nil || cmd.Name() != args[len(args)-1] {
			t.Fatalf("druid should expose %v", args)
		}
	}
	for _, removed := range [][]string{{"run"}, {"attach"}, {"command"}} {
		cmd, _, err := RootCmd.Find(removed)
		if err == nil && cmd != nil && cmd.Name() == removed[0] {
			t.Fatalf("druid should not expose removed top-level %s", removed[0])
		}
	}
}

func TestRootCommandDoesNotExposeCWDFlag(t *testing.T) {
	if flag := RootCmd.PersistentFlags().Lookup("cwd"); flag != nil {
		t.Fatal("druid should not expose --cwd")
	}
}
