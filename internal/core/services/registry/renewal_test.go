package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"oras.land/oras-go/v2/registry/remote/auth"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExpiredReadRetriesOnce(t *testing.T) {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			w.WriteHeader(401)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()
	client := renewingClient{client: auth.Client{Client: server.Client(), Cache: auth.NewCache()}}
	req, _ := http.NewRequest("HEAD", server.URL, nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || hits != 2 {
		t.Fatalf("status %d after %d requests", res.StatusCode, hits)
	}
}

func TestManagedSessionRenewsRejectedBearerForTheSameRepository(t *testing.T) {
	var expired, issued atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer renewed":
			w.WriteHeader(http.StatusOK)
			return
		case "Bearer expired":
			expired.Add(1)
		case "":
		default:
			t.Error("unexpected authorization")
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="registry",scope="repository:owner/app:pull"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	c := &OciClient{plainHTTP: true, httpClient: server.Client()}
	c.UseSessionTokens(host, func(_ context.Context, repo string) (string, error) {
		if repo != "owner/app" {
			t.Fatalf("unexpected repository %q", repo)
		}
		if issued.Add(1) == 1 {
			return "expired", nil
		}
		return "renewed", nil
	})
	repo, err := c.GetRepo(host + "/owner/app")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		req, _ := http.NewRequest(http.MethodHead, server.URL+"/v2/owner/app/manifests/latest", nil)
		res, err := repo.Client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status %d", res.StatusCode)
		}
	}
	if expired.Load() != 1 || issued.Load() != 2 {
		t.Fatalf("expired requests %d, tokens issued %d", expired.Load(), issued.Load())
	}
}
