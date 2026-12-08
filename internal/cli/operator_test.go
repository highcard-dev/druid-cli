package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/highcard-dev/druid-cli/internal/operatorapi"
	"github.com/spf13/cobra"
)

func TestOperatorCommandsUsePublicDeploymentRoutes(t *testing.T) {
	t.Setenv("DRUID_API_TOKEN", "fixture")
	var calls []string
	var callsMu sync.Mutex
	operator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsMu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		callsMu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing API bearer token")
		}
		switch r.URL.Path {
		case "/operator/game/api/v1/release":
			_ = json.NewEncoder(w).Encode(map[string]string{"digest": "sha256:fixture"})
		case "/operator/game/api/v1/command":
			var body operatorapi.RunCommandInput
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Command != "backup-assets" || !body.Sync {
				t.Errorf("got command %+v, %v", body, err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer operator.Close()

	execute := func(args ...string) (string, error) {
		var stdout bytes.Buffer
		root := &cobra.Command{Use: "druid", SilenceUsage: true}
		registerOperatorCommands(root)
		root.SetOut(&stdout)
		root.SetErr(&stdout)
		err := executeScoped(t.Context(), root, append([]string{"--operator-url", operator.URL + "/operator"}, args...))
		return stdout.String(), err
	}
	if out, err := execute("deployment", "game", "release"); err != nil || out != "{\n  \"digest\": \"sha256:fixture\"\n}\n" {
		t.Fatalf("release output %q, %v", out, err)
	}
	if _, err := execute("deployment", "game", "run", "backup-assets", "--wait"); err != nil {
		t.Fatal(err)
	}
	if _, err := execute("deployment", "../escape", "release"); err == nil {
		t.Fatal("invalid deployment ID was accepted")
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	if !reflect.DeepEqual(calls, []string{"GET /operator/game/api/v1/release", "POST /operator/game/api/v1/command"}) {
		t.Fatalf("unexpected requests: %v", calls)
	}
}

func TestConsoleLogsUseScopedTokenForWebSocket(t *testing.T) {
	t.Setenv("DRUID_API_TOKEN", "fixture")
	operator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/game/api/v1/token":
			if r.Header.Get("Authorization") != "Bearer fixture" {
				t.Error("missing bearer token")
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "scoped-console"})
		case "/game/ws/v1/serve/serve.0":
			if r.URL.Query().Get("token") != "scoped-console" || r.Header.Get("Authorization") != "" {
				t.Error("expected only the scoped WebSocket token")
			}
			upgrader := websocket.Upgrader{}
			connection, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer connection.Close()
			if err := connection.WriteMessage(websocket.TextMessage, []byte("ready\n")); err != nil {
				t.Error(err)
			}
			_ = connection.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		default:
			http.NotFound(w, r)
		}
	}))
	defer operator.Close()

	client, err := newOperatorClient(operator.URL, "game")
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := streamConsole(t.Context(), &output, client, operator.URL, "game", "serve.0"); err != nil {
		t.Fatal(err)
	}
	if output.String() != "ready\n" {
		t.Fatalf("unexpected console output %q", output.String())
	}
}
