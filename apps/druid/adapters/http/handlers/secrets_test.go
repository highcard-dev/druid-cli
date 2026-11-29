package handlers

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v4"
	appservices "github.com/highcard-dev/daemon/apps/druid/core/services"
	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
	"github.com/highcard-dev/daemon/internal/core/services"
)

type secretRouteStore struct{ ports.RuntimeScrollStore }

func (secretRouteStore) GetScroll(id string) (*domain.RuntimeScroll, error) {
	switch id {
	case "owned":
		return &domain.RuntimeScroll{ID: id, OwnerID: "alice"}, nil
	case "unclaimed":
		return &domain.RuntimeScroll{ID: id}, nil
	default:
		return nil, domain.ErrRuntimeScrollNotFound
	}
}

type secretRouteBackend struct {
	ports.RuntimeBackendInterface
	overrides map[string]string
}

func (b *secretRouteBackend) ReplaceDeploymentSecrets(_ context.Context, _ *domain.RuntimeScroll, overrides map[string]string) error {
	b.overrides = overrides
	return nil
}

func (b *secretRouteBackend) DeploymentSecretKeys(context.Context, *domain.RuntimeScroll) ([]string, error) {
	return slices.Collect(maps.Keys(b.overrides)), nil
}

func TestReplaceSecretsRequiresVerifiedRuntimeOwner(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := fmt.Sprintf(`{"keys":[{"kty":"RSA","kid":"issuer","alg":"RS256","n":"%s","e":"AQAB"}]}`, base64.RawURLEncoding.EncodeToString(key.N.Bytes()))
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, jwks) }))
	defer issuer.Close()
	authorizer, err := services.NewAuthorizer([]string{issuer.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	tokenFor := func(subject string) string {
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"sub": subject})
		token.Header["kid"] = "issuer"
		signed, err := token.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + signed
	}
	backend := &secretRouteBackend{}
	supervisor, err := appservices.NewRuntimeSupervisor(secretRouteStore{}, nil, ports.RuntimeBackendFactoryFunc(func(ports.ProcedureStatusObserver) (ports.RuntimeBackendInterface, error) {
		return backend, nil
	}), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewScrollHandler(supervisor, authorizer)
	handler.SetAllowUnauthenticatedPublic(true)
	routes := RouteHandlers{Server: NewRuntimeServer(NewHealthHandler(), handler), Websocket: &WebsocketHandler{}}
	public := fiber.New()
	RegisterPublicRoutes(public, routes)
	management := fiber.New()
	management.Use(func(c *fiber.Ctx) error {
		c.Locals("druid-workload-identity", ports.RuntimeWorkloadIdentity{Kind: "operator"})
		return c.Next()
	})
	RegisterManagementRoutes(management, routes)

	owner := tokenFor("alice")
	for _, tc := range []struct {
		name, path, authorization string
		app                       *fiber.App
		status                    int
	}{
		{"anonymous unsafe mode", "/owned/api/v1/secrets", "", public, 401},
		{"workload identity", "/owned/api/v1/secrets", "Bearer druid_wl_sample", public, 401},
		{"empty subject", "/owned/api/v1/secrets", tokenFor(""), public, 401},
		{"different owner", "/owned/api/v1/secrets", tokenFor("bob"), public, 403},
		{"ownerless runtime", "/unclaimed/api/v1/secrets", owner, public, 403},
		{"management TCP operator", "/api/v1/scrolls/owned/secrets", "", management, 403},
		{"matching owner", "/owned/api/v1/secrets", owner, public, 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend.overrides = nil
			req := httptest.NewRequest(http.MethodPut, tc.path, strings.NewReader(`{"KEY":"private-value","EMPTY":""}`))
			req.Header.Set("Authorization", tc.authorization)
			req.Header.Set("Content-Type", "application/json")
			res, err := tc.app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil || strings.Contains(string(body), "private-value") || res.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d, or response contained a value", res.StatusCode, tc.status)
			}
			if tc.status == 204 {
				if !maps.Equal(backend.overrides, map[string]string{"KEY": "private-value", "EMPTY": ""}) {
					t.Fatal("stored overrides differ from request")
				}
			} else if backend.overrides != nil {
				t.Fatal("denied request wrote overrides")
			}
		})
	}
	backend.overrides = map[string]string{"TOKEN": "private-value"}
	for _, tc := range []struct {
		id, header string
		status     int
	}{
		{"owned", "", 401}, {"owned", "Bearer druid_wl_sample", 401},
		{"owned", tokenFor("bob"), 403}, {"unclaimed", owner, 403}, {"owned", owner, 200},
	} {
		req := httptest.NewRequest(http.MethodGet, "/"+tc.id+"/api/v1/secrets", nil)
		req.Header.Set("Authorization", tc.header)
		res, err := public.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != tc.status || strings.Contains(string(body), "private-value") {
			t.Fatalf("metadata status = %d, want %d, or response contained a value", res.StatusCode, tc.status)
		}
		if tc.status == 200 {
			var metadata domain.DeploymentSecretMetadata
			if err := json.Unmarshal(body, &metadata); err != nil || !slices.Equal(metadata.Keys, []string{"TOKEN"}) {
				t.Fatal("response missing expected override name")
			}
		}
	}

}

func TestReadSecretOverridesAcceptsOnlyStringMaps(t *testing.T) {
	for _, body := range []string{"", "null", "[]", `{"KEY":null}`, `{"KEY":1}`, `{"KEY":{}}`, `{"X":"a","X":"b"}`, `{} {}`} {
		if _, err := readSecretOverrides([]byte(body)); err != fiber.ErrBadRequest {
			t.Errorf("accepted malformed object or returned diagnostic with request details")
		}
	}
	if values, err := readSecretOverrides([]byte("{}")); err != nil || values == nil || len(values) != 0 {
		t.Fatal("empty replacement should clear overrides")
	}
}
