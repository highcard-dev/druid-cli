//go:build integration

package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// Run with the app-publishing fixture. Only the OS credential store is replaced.
func TestDeviceLoginLive(t *testing.T) {
	session := os.Getenv("DRUID_E2E_APPROVER_SESSION")
	if session == "" {
		t.Skip("requires an isolated Auth service and approver")
	}
	keyring.MockInit()
	t.Setenv("DRUID_API_TOKEN", "")
	t.Setenv("DRUID_TOKEN_FILE", "")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	cmd := newDeviceLoginCommand()
	cmd.SetArgs([]string{"--no-browser"})
	cmd.SetOut(writer)
	done := make(chan error, 1)
	go func() { err := cmd.ExecuteContext(ctx); writer.CloseWithError(err); done <- err }()
	scanner := bufio.NewScanner(reader)
	if !scanner.Scan() {
		t.Fatalf("missing challenge: %v", scanner.Err())
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) != 6 || fields[4] != "code" {
		t.Fatal("unexpected device challenge")
	}
	code := fields[5]
	if _, err := callAuth(ctx, "/device?user_code="+code, session, nil); err != nil {
		t.Fatal(err)
	}
	response, err := callAuth(ctx, "/device/approve", session, map[string]string{"userCode": code})
	if err != nil || response.Error != "" {
		t.Fatalf("approval failed: %v %s", err, response.Error)
	}
	for scanner.Scan() {
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	jwt, err := druidBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(os.Getenv("DRUID_E2E_USER_TOKEN_FILE"), []byte(jwt), 0600); err != nil {
		t.Fatal(fmt.Errorf("record fixture JWT: %w", err))
	}
}
