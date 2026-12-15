package registry

import (
	"net/http"
	"net/http/httptest"
	"oras.land/oras-go/v2/registry/remote/auth"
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
