package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func runScopedCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "druid", SilenceUsage: true}
	root.PersistentFlags().String("config", "", "fixture config")
	registerOperatorCommands(root)
	registerPublicUICommands(root)
	configureScopeHelp(root)
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetErr(&output)
	err := executeScoped(t.Context(), root, args)
	return output.String(), err
}

func TestScopedHelpAndCompletion(t *testing.T) {
	for _, args := range [][]string{
		{"--config", "deployment", "deployment", "game", "console", "list", "--help"},
		{"help", "deployment", "game", "console", "list"},
	} {
		out, err := runScopedCommand(t, args...)
		if err != nil || !strings.Contains(out, "druid deployment <id> console list") {
			t.Fatalf("%v: %q, %v", args, out, err)
		}
	}
	if out, err := runScopedCommand(t, "__complete", "deployment", "game", "console", ""); err != nil ||
		!strings.Contains(out, "list") || !strings.Contains(out, "logs") {
		t.Fatalf("console completion: %q, %v", out, err)
	}
	if out, err := runScopedCommand(t, "__complete", "app", ""); err != nil || out != ":4\n" {
		t.Fatalf("ID completion: %q, %v", out, err)
	}
	for _, args := range [][]string{{"deployment", "console", "list"}, {"app", "show"}, {"app", "list"},
		{"platform", "summon", "ref"}, {"deployment-ui", "publish", "game", "app"}, {"publish", "example"}} {
		if _, err := runScopedCommand(t, args...); err == nil {
			t.Fatalf("unexpected success for %v", args)
		}
	}
}

func TestScopedCollectionsAndResourceRoutes(t *testing.T) {
	const target = "registry.test/owner/backup"
	backup := target + "@sha256:" + strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := r.Header.Get("Authorization")
		switch r.Method + " " + r.URL.Path {
		case "GET /scrolls/v1/plans", "GET /core/v1/registry/repositories", "GET /engine/api/v1/deployment/game/endpoints":
			if authorization != "Bearer owner-jwt" {
				t.Error("expected token")
			}
			fmt.Fprint(w, "[]")
		case "GET /engine/api/v1/deployments":
			if authorization != "Bearer owner-session" {
				t.Error("deployment list requires the saved login")
			}
			fmt.Fprint(w, "null")
		case "GET /core/v1/apps":
			if authorization != "" {
				t.Error("App exploration must be public")
			}
			fmt.Fprint(w, "[]")
		case "GET /core/v1/apps/example", "GET /core/v1/apps/mine", "POST /core/v1/apps",
			"GET /game/api/v1/consoles", "GET /game/api/v1/health", "GET /game/api/v1/scroll",
			"GET /game/api/v1/ports", "GET /game/api/v1/queue":
			if authorization != "Bearer owner-jwt" {
				t.Error("resource commands require an owner token")
			}
			fmt.Fprint(w, "{}")
		case "PATCH /core/v1/apps/example", "POST /game/api/v1/apps/example/publish":
			var body map[string]bool
			flag := "public"
			if strings.Contains(r.URL.Path, "/publish") {
				flag = "with_build"
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body[flag] || authorization != "Bearer owner-jwt" {
				t.Errorf("expected an authenticated request with %s enabled, got %v (%v)", flag, body, err)
			}
			fmt.Fprint(w, "{}")
		case "POST /core/v1/mana/deployment", "DELETE /engine/api/v1/deployment/game", "PUT /operator/api/v1/backup":
			if authorization != "Bearer owner-session" {
				t.Error("platform command requires the saved login")
			}
			switch r.Method {
			case "POST":
				fmt.Fprint(w, `{"id":"game"}`)
			case "DELETE":
				if r.URL.Query().Get("purge") != "true" {
					t.Error("expected purge flag")
				}
				w.WriteHeader(http.StatusNoContent)
			case "PUT":
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["deployment_id"] != "game" || body["target"] != target+":snapshot" {
					t.Errorf("unexpected backup request %v (%v)", body, err)
				}
				fmt.Fprintf(w, `{"id":"operation","status":"Done","artifact":%q}`, backup)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("DRUID_CREDENTIAL_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("DRUID_API_TOKEN", "owner-jwt")
	t.Setenv("DRUID_TOKEN_FILE", "")
	if err := saveLoginCredential("owner-session"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"deployments", "list", "--platform-url", server.URL}, "[]\n"},
		{[]string{"apps", "explore", "--api-url", server.URL + "/core"}, "[]\n"},
		{[]string{"apps", "list", "--api-url", server.URL + "/core"}, "{}\n"},
		{[]string{"apps", "create", "--api-url", server.URL + "/core"}, "{}\n"},
		{[]string{"app", "example", "show", "--api-url", server.URL + "/core"}, "{}\n"},
		{[]string{"app", "example", "visibility", "public", "--api-url", server.URL + "/core"}, "{}\n"},
		{[]string{"deployments", "summon", "ref", "--plan", "standard", "--platform-url", server.URL}, "game\n"},
		{[]string{"deployment", "game", "delete", "--purge", "--platform-url", server.URL}, ""},
		{[]string{"deployments", "plans", "a/b:c", "--platform-url", server.URL}, "[]\n"},
		{[]string{"deployments", "repositories", "--platform-url", server.URL}, "[]\n"},
		{[]string{"deployment", "game", "endpoints", "--platform-url", server.URL}, "[]\n"},
		{[]string{"deployment", "game", "console", "list", "--operator-url", server.URL}, "{}\n"},
		{[]string{"deployment", "game", "health", "--operator-url", server.URL}, "{}\n"},
		{[]string{"deployment", "game", "inspect", "--operator-url", server.URL}, "{}\n"},
		{[]string{"deployment", "game", "ports", "--operator-url", server.URL}, "{}\n"},
		{[]string{"deployment", "game", "queue", "--operator-url", server.URL}, "{}\n"},
		{[]string{"deployment", "game", "backup", target + ":snapshot", "--backup-api-url", server.URL + "/operator"}, backup + "\n"},
		{[]string{"deployment", "game", "ui", "publish", "example", "--build", "--operator-url", server.URL}, "{}\n"},
	} {
		if out, err := runScopedCommand(t, tc.args...); err != nil || out != tc.want {
			t.Fatalf("%v: %q, %v", tc.args, out, err)
		}
	}
}

func TestOperatorFollowsSelectedPlatform(t *testing.T) {
	t.Setenv("DRUID_OPERATOR_URL", "")
	t.Setenv("DRUID_PLATFORM_URL", "https://api-selfhosted.druid.gg")
	if defaultOperator(platformURL()) != "https://deployments.druid.gg" {
		t.Fatal("missing hosted operator")
	}
	if _, err := runScopedCommand(t, "deployment", "game", "health", "--platform-url", "https://custom.invalid"); err == nil || !strings.Contains(err.Error(), "--operator-url") {
		t.Fatalf("expected operator setup instructions, got %v", err)
	}
	t.Setenv("DRUID_OPERATOR_URL", "https://operator.invalid")
	if defaultOperator("https://custom.invalid") != "https://operator.invalid" {
		t.Fatal("operator override lost")
	}
}

func TestLinkedApps(t *testing.T) {
	t.Setenv("DRUID_API_TOKEN", "fixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/core/v1/apps/mine" {
			t.Errorf("path %s", r.URL.Path)
		}
		fmt.Fprint(w, `[{"deploymentId":"game","id":"a"},{"deploymentId":"other","id":"b"},{"deploymentId":null,"id":"c"}]`)
	}))
	defer server.Close()
	out, err := runScopedCommand(t, "deployment", "game", "apps", "--platform-url", server.URL)
	if err != nil || out != "[{\"deploymentId\":\"game\",\"id\":\"a\"}]\n" {
		t.Fatalf("unexpected results %q %v", out, err)
	}
}
