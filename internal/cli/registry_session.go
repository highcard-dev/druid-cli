package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/highcard-dev/druid-cli/internal/core/services/registry"
)

const defaultManagedRegistryHost = "artifacts.druid.gg"

func managedRegistryHost() string {
	if host := os.Getenv("DRUID_REGISTRY_HOST"); host != "" {
		return host
	}
	return defaultManagedRegistryHost
}

func registryClientFor(action string) *registry.OciClient {
	client := registry.NewOciClient(loadRegistryStore())
	host := managedRegistryHost()
	if path := os.Getenv("DRUID_REGISTRY_TOKEN_FILE"); path != "" {
		client.UseMountedToken(host, func() (string, error) {
			file, err := os.Open(path)
			if err != nil {
				return "", err
			}
			defer file.Close()
			return readRegistryGrant(file, host)
		})
		return client
	}
	client.UseSessionTokens(host, func(ctx context.Context, repository string) (string, error) {
		session, err := loginCredential()
		if err != nil {
			// A public pull also works on headless machines without a keyring.
			if action == "pull" {
				return "", nil
			}
			return "", fmt.Errorf("read Druid session (run druid login): %w", err)
		}
		base := authURL()
		if err := validateAuthURL(base); err != nil {
			return "", err
		}
		if !strings.HasSuffix(base, "/v2") {
			return "", fmt.Errorf("expected Druid Auth URL ending in /v2")
		}
		body, err := json.Marshal(map[string]string{"repository": repository, "action": action})
		if err != nil {
			return "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/v2")+"/v1/registry/token", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+session)
		res, err := newAPIHTTPClient(30 * time.Second).Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		// The registry handles anonymous pulls for public projects.
		if res.StatusCode == http.StatusForbidden && action == "pull" {
			return "", nil
		}
		if err := checkAPIResponse(res); err != nil {
			return "", fmt.Errorf("Druid registry authorization: %w", err)
		}
		return readRegistryGrant(res.Body, host)
	})
	return client
}

func readRegistryGrant(reader io.Reader, host string) (string, error) {
	var grant struct{ Token, Registry string }
	if err := json.NewDecoder(io.LimitReader(reader, 64*1024)).Decode(&grant); err != nil {
		return "", err
	}
	if grant.Registry != host || grant.Token == "" {
		return "", fmt.Errorf("invalid token for requested registry")
	}
	return grant.Token, nil
}
