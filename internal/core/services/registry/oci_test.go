package registry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	ocidigest "github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestPushIdenticalReleaseHasStableDigest(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "scroll.yaml"), []byte("name: fixture\napp_version: '1.0.0'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(folder, ".meta"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, ".meta", "en-US.md"), []byte("---\nname: Fixture\n---\nFixture.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	srv := fakeRegistry(t)
	client := &OciClient{credentialStore: NewCredentialStore(nil), plainHTTP: true}
	repo := strings.TrimPrefix(srv.URL, "http://") + "/test/reproducible"
	var first v1.Descriptor
	var firstLayers []string
	for i := 0; i < 32; i++ {
		tag := fmt.Sprintf("build-%d", i)
		desc, err := client.Push(folder, repo, tag, map[string]string{"org.opencontainers.image.created": "1970-01-01T00:00:00Z"}, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Get(srv.URL + "/v2/test/reproducible/manifests/" + tag)
		if err != nil {
			t.Fatal(err)
		}
		var manifest v1.Manifest
		err = json.NewDecoder(response.Body).Decode(&manifest)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		var layers []string
		for _, layer := range manifest.Layers {
			layers = append(layers, layer.Annotations["org.opencontainers.image.title"]+"@"+layer.Digest.String())
		}
		if i == 0 {
			first, firstLayers = desc, layers
		} else if desc.Digest != first.Digest {
			t.Fatalf("identical rebuild changed digest: first layers %v; rebuild layers %v", firstLayers, layers)
		}
	}
}

// fakeRegistry returns a plain-HTTP httptest server that implements the bare
// minimum of the OCI Distribution spec so that oras.Copy can complete a push.
func fakeRegistry(t *testing.T) *httptest.Server {
	t.Helper()
	blobs := map[string][]byte{}
	manifests := map[string][]byte{}
	manifestTypes := map[string]string{}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /v2/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tags/list") {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"tags":[]}`))
			return
		}
		if strings.Contains(r.URL.Path, "/blobs/") {
			digest := strings.Split(r.URL.Path, "/blobs/")[1]
			if data, ok := blobs[digest]; ok {
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
				w.Header().Set("Docker-Content-Digest", digest)
				w.WriteHeader(http.StatusOK)
				w.Write(data)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.Contains(r.URL.Path, "/manifests/") {
			ref := strings.Split(r.URL.Path, "/manifests/")[1]
			if data, ok := manifests[ref]; ok {
				w.Header().Set("Content-Type", manifestTypes[ref])
				w.Header().Set("Docker-Content-Digest", ocidigest.FromBytes(data).String())
				w.WriteHeader(http.StatusOK)
				w.Write(data)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("HEAD /v2/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/blobs/")
		if len(parts) == 2 {
			digest := parts[1]
			if data, ok := blobs[digest]; ok {
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
				w.Header().Set("Docker-Content-Digest", digest)
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		parts = strings.Split(r.URL.Path, "/manifests/")
		if len(parts) == 2 {
			ref := parts[1]
			if data, ok := manifests[ref]; ok {
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
				w.Header().Set("Content-Type", manifestTypes[ref])
				w.Header().Set("Docker-Content-Digest", ocidigest.FromBytes(data).String())
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})

	mux.HandleFunc("POST /v2/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", fmt.Sprintf("%s?upload=1", r.URL.Path))
		w.WriteHeader(http.StatusAccepted)
	})

	mux.HandleFunc("PUT /v2/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		digest := r.URL.Query().Get("digest")
		if digest != "" {
			body := make([]byte, r.ContentLength)
			r.Body.Read(body)
			blobs[digest] = body
			w.Header().Set("Docker-Content-Digest", digest)
			w.WriteHeader(http.StatusCreated)
			return
		}
		if strings.Contains(r.URL.Path, "/manifests/") {
			ref := strings.Split(r.URL.Path, "/manifests/")[1]
			body := make([]byte, r.ContentLength)
			r.Body.Read(body)
			bodyDigest := ocidigest.FromBytes(body).String()
			manifests[ref] = body
			manifests[bodyDigest] = body
			manifestTypes[ref] = r.Header.Get("Content-Type")
			manifestTypes[bodyDigest] = r.Header.Get("Content-Type")
			w.WriteHeader(http.StatusCreated)
			return
		}
		body := make([]byte, r.ContentLength)
		r.Body.Read(body)
		w.WriteHeader(http.StatusCreated)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestValidateCredentialsUsesPlainHTTPEnv(t *testing.T) {
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")

	srv := fakeRegistry(t)
	registryHost := strings.TrimPrefix(srv.URL, "http://")

	if err := ValidateCredentials(registryHost, "admin", "admin"); err != nil {
		t.Fatalf("ValidateCredentials failed: %v", err)
	}
}

func TestNewFileStoreUsesReproducibleTarsByDefault(t *testing.T) {
	client := NewOciClient(NewCredentialStore(nil))
	store, err := client.newFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if !store.TarReproducible {
		t.Fatal("TarReproducible = false, want true")
	}
}

func TestDisableTarReproducible(t *testing.T) {
	client := NewOciClient(NewCredentialStore(nil))
	client.DisableTarReproducible()
	store, err := client.newFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.TarReproducible {
		t.Fatal("TarReproducible = true, want false")
	}
}

// TestPushDataChunkPathNotDoubled calls OciClient.Push directly with a
// relative scroll folder containing a data directory, pushing to a fake
// in-process OCI registry. This verifies the data-chunk file paths are
// resolved correctly (store-relative) and do not get doubled.
//
// Regression test for: when the scroll dir is a relative path like
// ./scrolls/minecraft/1.17, the ORAS file store root is resolved to an
// absolute path internally. Passing the full relative chunkFullPath
// (scrolls/minecraft/1.17/data/<file>) to fs.Add caused the store to look
// for <abs-root>/scrolls/minecraft/1.17/data/<file> which doesn't exist.
func TestPushDataChunkPathNotDoubled(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	srv := fakeRegistry(t)
	// httptest URL is http://127.0.0.1:<port>; strip scheme for oras.
	registryHost := strings.TrimPrefix(srv.URL, "http://")

	// Build a minimal scroll directory tree via a relative path.
	relFolder := filepath.Join("scrolls", "minecraft", "1.17")
	if err := os.MkdirAll(relFolder, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(relFolder, "scroll.yaml"),
		[]byte("name: test\nversion: 0.1.0\napp_version: \"1.17\"\n"),
		0644,
	); err != nil {
		t.Fatal(err)
	}

	// Create a data directory with a file – this is the path that was doubled.
	dataDir := filepath.Join(relFolder, "data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "server.properties"), []byte("motd=test\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create an OciClient configured for plain HTTP pointing at our fake registry.
	credStore := NewCredentialStore([]domain.RegistryCredential{})
	client := &OciClient{
		credentialStore: credStore,
		plainHTTP:       true,
	}

	repoRef := registryHost + "/test/scroll"

	_, err := client.Push(relFolder, repoRef, "1.17", map[string]string{}, false, nil)
	if err != nil {
		t.Fatalf("Push failed unexpectedly: %v", err)
	}
}

func TestResolveAnnotationInfoReadsManifestAnnotations(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	srv := fakeRegistry(t)
	registryHost := strings.TrimPrefix(srv.URL, "http://")

	folder := filepath.Join("scrolls", "cs2server")
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "scroll.yaml"), []byte("name: test\nversion: 0.1.0\napp_version: cs2server\n"), 0644); err != nil {
		t.Fatal(err)
	}

	client := &OciClient{
		credentialStore: NewCredentialStore([]domain.RegistryCredential{}),
		plainHTTP:       true,
	}
	repoRef := registryHost + "/test/scroll"
	if _, err := client.Push(folder, repoRef, "cs2server-prebuild", map[string]string{
		"gg.druid.scroll.minDisk": "70Gi",
		"gg.druid.scroll.minRam":  "1Gi",
		"gg.druid.scroll.minCpu":  "0.5",
		"gg.druid.scroll.smart":   "true",
	}, false, nil); err != nil {
		t.Fatalf("Push failed unexpectedly: %v", err)
	}

	info, err := client.ResolveAnnotationInfo(repoRef + ":cs2server-prebuild")
	if err != nil {
		t.Fatal(err)
	}
	if info.MinDisk != "70Gi" || info.MinRam != "1Gi" || info.MinCpu != "0.5" || !info.Smart {
		t.Fatalf("annotation info = %#v", info)
	}
}

func TestPushPullExecutableDataChunkPreservesMode(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	srv := fakeRegistry(t)
	registryHost := strings.TrimPrefix(srv.URL, "http://")

	relFolder := filepath.Join("scrolls", "lgsm", "arkserver")
	dataDir := filepath.Join(relFolder, "data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relFolder, "scroll.yaml"), []byte("name: test\nversion: 0.1.0\napp_version: arkserver\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "arkserver"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}

	client := &OciClient{
		credentialStore: NewCredentialStore([]domain.RegistryCredential{}),
		plainHTTP:       true,
	}

	repoRef := registryHost + "/test/scroll"
	scrollFile := &domain.File{
		Chunks: []*domain.Chunks{
			{Name: "lgsm-launcher", Path: "arkserver"},
		},
	}
	if _, err := client.Push(relFolder, repoRef, "arkserver", map[string]string{}, false, scrollFile); err != nil {
		t.Fatalf("Push failed unexpectedly: %v", err)
	}

	pullDir := filepath.Join("pull", "arkserver")
	if err := client.PullSelective(pullDir, repoRef+":arkserver", true, nil); err != nil {
		t.Fatalf("Pull failed unexpectedly: %v", err)
	}

	info, err := os.Stat(filepath.Join(pullDir, "data", "arkserver"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0755 {
		t.Fatalf("data/arkserver mode = %v, want 0755", got)
	}
}

func TestPreserveReleaseManifestRoundTrip(t *testing.T) {
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")
	srv := fakeRegistry(t)
	registryHost := strings.TrimPrefix(srv.URL, "http://")
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "scroll.yaml"), []byte("name: test\nversion: 0.1.0\napp_version: test\n"), 0644); err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":123}`)
	if err := os.WriteFile(filepath.Join(folder, "manifest.json"), want, 0644); err != nil {
		t.Fatal(err)
	}
	client := &OciClient{credentialStore: NewCredentialStore(nil), plainHTTP: true}
	repo := registryHost + "/test/preserve-release"
	if err := os.MkdirAll(filepath.Join(folder, "data"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"declared.txt", "runtime-created.txt"} {
		if err := os.WriteFile(filepath.Join(folder, "data", name), []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	scrollFile := &domain.File{Chunks: []*domain.Chunks{{Name: "declared", Path: "declared.txt"}}}
	if _, err := client.PushWithOptions(folder, repo, "backup", nil, false, scrollFile, TransferOptions{PreserveReleaseManifest: true}); err != nil {
		t.Fatalf("push backup: %v", err)
	}
	pullDir := t.TempDir()
	if err := client.PullSelectiveWithOptions(pullDir, repo+":backup", true, nil, TransferOptions{PreserveReleaseManifest: true}); err != nil {
		t.Fatalf("restore backup: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(pullDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("restored release manifest = %s, want %s", got, want)
	}
	for _, name := range []string{"declared.txt", "runtime-created.txt"} {
		got, err := os.ReadFile(filepath.Join(pullDir, "data", name))
		if err != nil || string(got) != name {
			t.Fatalf("backup omitted runtime data %s: %s (%v)", name, got, err)
		}
	}
}

func TestPreserveReleaseManifestRequiresSnapshotDescriptor(t *testing.T) {
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")
	srv := fakeRegistry(t)
	registryHost := strings.TrimPrefix(srv.URL, "http://")
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "scroll.yaml"), []byte("name: test\nversion: 0.1.0\napp_version: test\n"), 0644); err != nil {
		t.Fatal(err)
	}
	client := &OciClient{credentialStore: NewCredentialStore(nil), plainHTTP: true}
	repo := registryHost + "/test/missing-release"
	if _, err := client.Push(folder, repo, "release", nil, false, nil); err != nil {
		t.Fatalf("push normal release: %v", err)
	}
	err := client.PullSelectiveWithOptions(t.TempDir(), repo+":release", true, nil, TransferOptions{PreserveReleaseManifest: true})
	if err == nil || !strings.Contains(err.Error(), "preserve-release-manifest requires manifest.json") {
		t.Fatalf("preserving missing descriptor error = %v", err)
	}
}

func TestFetchFileReadsScrollYAMLDescriptor(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	srv := fakeRegistry(t)
	registryHost := strings.TrimPrefix(srv.URL, "http://")

	folder := filepath.Join("scrolls", "fetch-file")
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatal(err)
	}
	scrollYAML := []byte("name: test\nversion: 0.1.0\napp_version: \"1.0\"\n")
	if err := os.WriteFile(filepath.Join(folder, "scroll.yaml"), scrollYAML, 0644); err != nil {
		t.Fatal(err)
	}

	client := &OciClient{
		credentialStore: NewCredentialStore([]domain.RegistryCredential{}),
		plainHTTP:       true,
	}
	repoRef := registryHost + "/test/fetch-file"
	if _, err := client.Push(folder, repoRef, "1.0", map[string]string{}, false, nil); err != nil {
		t.Fatalf("Push failed unexpectedly: %v", err)
	}

	got, err := client.FetchFile(repoRef+":1.0", "./scroll.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(scrollYAML) {
		t.Fatalf("scroll.yaml = %q, want %q", got, scrollYAML)
	}
	if _, err := client.FetchFile(repoRef+":1.0", "missing.txt"); err == nil || !strings.Contains(err.Error(), "missing.txt not found") {
		t.Fatalf("missing error = %v, want clear not found", err)
	}
}

func TestPushAnnotatesNamedVolumeLayers(t *testing.T) {
	folder := t.TempDir()
	volumeDir := filepath.Join(folder, "data", "app")
	if err := os.MkdirAll(volumeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "scroll.yaml"), []byte("name: game\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volumeDir, "index.html"), []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	srv := fakeRegistry(t)
	client := &OciClient{credentialStore: NewCredentialStore(nil), plainHTTP: true}
	scroll := &domain.File{Volumes: map[string]domain.Volume{
		"app": {Size: "1Gi", Chunks: []*domain.Chunks{{Name: "index", Path: "index.html"}, {Name: "generated", Path: "generated.bin"}}},
	}}
	if _, err := client.Push(folder, strings.TrimPrefix(srv.URL, "http://")+"/test/game", "release", nil, false, scroll); err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(srv.URL + "/v2/test/game/manifests/release")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var manifest v1.Manifest
	if err := json.NewDecoder(response.Body).Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	for _, layer := range manifest.Layers {
		if layer.Annotations["org.opencontainers.image.title"] == "data/app/index.html" &&
			layer.Annotations["gg.druid.scroll.volume"] == "app" {
			return
		}
	}
	t.Fatalf("missing named volume layer: %+v", manifest.Layers)
}
