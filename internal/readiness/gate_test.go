package readiness

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/highcard-dev/daemon/internal/core/domain"
)

func TestHTTPProbeMatchesKubeRedirects(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/failed", http.StatusFound)
		case "/cross":
			http.Redirect(w, r, "http://different.invalid/", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/failed":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer s.Close()
	u, _ := url.Parse(s.URL)
	host, p, _ := net.SplitHostPort(u.Host)
	port, _ := strconv.Atoi(p)
	for path, want := range map[string]string{"/ok": "", "/same": "HTTP503", "/cross": "", "/loop": "ProbeFailed", "/failed": "HTTP503"} {
		if got := probe(context.Background(), domain.ProbeConfig{Kind: "http", Path: path, Port: port, TimeoutSeconds: 1}, host); got != want {
			t.Errorf("%s: %q want %q", path, got, want)
		}
	}
	if got := probe(context.Background(), domain.ProbeConfig{Kind: "tcp", Port: port, TimeoutSeconds: 1}, host); got != "" {
		t.Errorf("tcp: %s", got)
	}
}
func TestStaleFrontendSnapshotIsIgnored(t *testing.T) {
	g := gate{status: Status{Epoch: "fresh", Revision: 2, Member: Member{Host: "current", Identity: "live"}}}
	for _, r := range []Request{{Epoch: "previous", Revision: 2, Member: &Member{}}, {Epoch: "fresh", Revision: 1, Member: &Member{}}} {
		got := g.control(context.Background(), r)
		if got.Member.Identity != "live" || got.Revision != 2 {
			t.Fatalf("stale snapshot applied: %+v", got)
		}
	}
	got := g.control(context.Background(), Request{Epoch: "fresh", Revision: 2, Member: &Member{}})
	if got.Revision != 3 || got.Health.Ready != 0 || got.Member.Identity != "" {
		t.Fatal("removal failed")
	}
}

func TestConsecutiveProbesAfterTransportFailure(t *testing.T) {
	g := gate{config: Config{Probe: domain.ProbeConfig{SuccessThreshold: 2, FailureThreshold: 2, TimeoutSeconds: 1}}, status: Status{Member: Member{Host: "127.0.0.1"}}}
	check := func(result string, want int) {
		t.Helper()
		g.observe(result)
		if int(g.status.Health.Ready) != want {
			t.Fatalf("probe %q produced %+v, want %d ready", result, g.status.Health, want)
		}
	}
	check("", 0)
	check("", 1)
	check("HTTP503", 1)
	check("", 1)
	check("HTTP503", 1)
	check("HTTP503", 0)
	check("", 0)
	check("", 1)
	// A failed application dial immediately withdraws the target.
	client, peer := net.Pipe()
	defer peer.Close()
	g.forward(context.Background(), client, 0)
	if g.status.Health.Ready != 0 || g.status.Health.Reason != "ConnectionFailed" {
		t.Fatal(g.status.Health)
	}
	check("", 0)
	check("", 1)
}
