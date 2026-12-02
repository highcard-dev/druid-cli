package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"
)

const sessionService = "Druid CLI"

func authURL() string {
	if value := os.Getenv("DRUID_AUTH_URL"); value != "" {
		return strings.TrimRight(value, "/")
	}
	return "https://api.druid.gg/auth/v2"
}
func validateAuthURL(value string) error {
	endpoint, err := url.Parse(value)
	if err != nil || endpoint.Host == "" || endpoint.User != nil {
		return errors.New("invalid Auth URL")
	}
	if endpoint.Scheme == "https" {
		return nil
	}
	if endpoint.Scheme == "http" && (endpoint.Hostname() == "localhost" || endpoint.Hostname() == "127.0.0.1" || endpoint.Hostname() == "::1") {
		return nil
	}
	return errors.New("Auth URL requires HTTPS outside localhost")
}

type deviceResponse struct {
	Code     string `json:"device_code"`
	UserCode string `json:"user_code"`
	Verify   string `json:"verification_uri_complete"`
	Expires  int    `json:"expires_in"`
	Interval int    `json:"interval"`
	Session  string `json:"access_token"`
	Token    string `json:"token"`
	Error    string `json:"error"`
}

func callAuth(ctx context.Context, path, session string, data map[string]string) (deviceResponse, error) {
	var result deviceResponse
	base := authURL()
	if err := validateAuthURL(base); err != nil {
		return result, err
	}
	method := http.MethodGet
	var body io.Reader
	if data != nil {
		method = http.MethodPost
		payload, err := json.Marshal(data)
		if err != nil {
			return result, err
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return result, err
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if session != "" {
		req.Header.Set("Authorization", "Bearer "+session)
	}
	resp, err := newAPIHTTPClient(15 * time.Second).Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&result); err != nil {
		return result, err
	}
	if resp.StatusCode/100 != 2 && result.Error == "" {
		return result, fmt.Errorf("Auth returned %s", resp.Status)
	}
	return result, nil
}

func newDeviceLoginCommand() *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{Use: "login", Short: "Sign in to your Druid account", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		challenge, err := callAuth(cmd.Context(), "/device/code", "", map[string]string{"client_id": "druid-cli"})
		if err != nil {
			return err
		}
		if challenge.Code == "" || challenge.UserCode == "" || challenge.Interval < 1 || challenge.Expires < 1 {
			return errors.New("Auth returned an invalid device challenge")
		}
		if err = validateAuthURL(challenge.Verify); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Open %s and confirm code %s\n", challenge.Verify, challenge.UserCode)
		var browser *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			browser = exec.Command("open", challenge.Verify)
		case "linux":
			browser = exec.Command("xdg-open", challenge.Verify)
		case "windows":
			browser = exec.Command("rundll32", "url.dll,FileProtocolHandler", challenge.Verify)
		}
		if !noBrowser && browser != nil && browser.Start() == nil {
			go browser.Wait()
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration(challenge.Expires)*time.Second)
		defer cancel()
		interval := time.Duration(challenge.Interval) * time.Second
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(interval):
			}
			response, err := callAuth(ctx, "/device/token", "", map[string]string{"client_id": "druid-cli", "device_code": challenge.Code, "grant_type": "urn:ietf:params:oauth:grant-type:device_code"})
			if err != nil {
				return err
			}
			switch response.Error {
			case "authorization_pending":
				continue
			case "slow_down":
				interval += 5 * time.Second
				continue
			case "":
			default:
				return fmt.Errorf("device login failed: %s", response.Error)
			}
			if response.Session == "" {
				return errors.New("Auth returned an empty session")
			}
			if err = keyring.Set(sessionService, authURL(), response.Session); err != nil {
				return fmt.Errorf("save session in system credential store: %w", err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Signed in to Druid.")
			return nil
		}
	}}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Print the approval URL without opening a browser")
	return cmd
}

func druidBearerToken() (string, error) {
	if path := os.Getenv("DRUID_TOKEN_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if token := strings.TrimSpace(string(data)); token != "" {
			return token, nil
		}
		return "", errors.New("empty deployment token file")
	}
	if token := strings.TrimSpace(os.Getenv("DRUID_API_TOKEN")); token != "" {
		return token, nil
	}
	session, err := keyring.Get(sessionService, authURL())
	if err != nil {
		return "", fmt.Errorf("read Druid session (run druid login): %w", err)
	}
	result, err := callAuth(context.Background(), "/token", session, nil)
	if err != nil {
		return "", err
	}
	if result.Token == "" {
		return "", errors.New("session expired; run druid login")
	}
	return result.Token, nil
}
