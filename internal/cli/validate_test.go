package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateProviderCreation(t *testing.T) {
	dir := t.TempDir()
	saved := strict
	strict = true
	t.Cleanup(func() { strict = saved })
	for _, tc := range []struct {
		identity string
		valid    bool
	}{
		{"permissions: [app:create]", true},
		{"permissions: [app:create, app:publish]", false},
		{"permissions: [app:create], app_id: 0ed58962-7633-403f-b88e-10639a9902ad", false},
		{"permissions: [app:publish], app_id: 0ed58962-7633-403f-b88e-10639a9902ad", true},
	} {
		doc := "name: author\ndesc: Provider validation\nversion: 1.0.0\napp_version: 1.0\ncommands:\n  provider:\n    run: once\n    identity: {" + tc.identity + "}\n    procedures:\n      - image: busybox\n"
		if err := os.WriteFile(filepath.Join(dir, "scroll.yaml"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := *ValidateCmd
		cmd.SetContext(context.Background())
		if err := cmd.RunE(&cmd, []string{dir}); (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.identity, err)
		}
	}
}
