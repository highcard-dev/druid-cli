package registry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	digest "github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/registry/remote"
)

type fixtureLayer string

func (s fixtureLayer) Fetch(context.Context, v1.Descriptor) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(string(s))), nil
}

func TestInterruptedLayerAcknowledgement(t *testing.T) {
	const content = "fixture"
	desc := v1.Descriptor{MediaType: v1.MediaTypeImageLayer, Digest: digest.FromString(content), Size: int64(len(content))}
	var puts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if puts.Load() == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.FormatInt(desc.Size, 10))
			w.Header().Set("Docker-Content-Digest", desc.Digest.String())
			w.WriteHeader(http.StatusOK)
		case http.MethodPost:
			w.Header().Set("Location", "/v2/owner/app/blobs/uploads/id")
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPut:
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != content {
				t.Errorf("wrong layer data: %v", err)
			}
			puts.Add(1)
			// The server stored the complete layer but the client lost the acknowledgement.
			panic(http.ErrAbortHandler)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer server.Close()
	repo, err := remote.NewRepository(strings.TrimPrefix(server.URL, "http://") + "/owner/app")
	if err != nil {
		t.Fatal(err)
	}
	repo.PlainHTTP = true
	repo.Client = server.Client()
	var uploaded atomic.Int64
	uploaded.Store(11)
	skipped, err := pushBlobWithRetry(t.Context(), fixtureLayer(content), repo, desc, 1, &uploaded)
	if err != nil || !skipped || puts.Load() != 1 || uploaded.Load() != 11+desc.Size {
		t.Fatalf("recovered=%t PUTs=%d uploaded=%d err=%v", skipped, puts.Load(), uploaded.Load(), err)
	}
}

func TestStalledProbeHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
			t.Error("request not cancelled")
		}
	}))
	defer server.Close()
	repo, err := remote.NewRepository(strings.TrimPrefix(server.URL, "http://") + "/owner/app")
	if err != nil {
		t.Fatal(err)
	}
	repo.PlainHTTP = true
	repo.Client = server.Client()
	desc := v1.Descriptor{MediaType: v1.MediaTypeImageLayer, Digest: digest.FromString("test"), Size: 4}
	_, err = pushBlobWithRetry(ctx, fixtureLayer("test"), repo, desc, 3, new(atomic.Int64))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
