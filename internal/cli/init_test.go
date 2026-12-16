package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"

	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitRejectsNonemptyDirectoryBeforeDownload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "package.json")
	if err := os.WriteFile(path, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := newInitCommand()
	cmd.SetArgs([]string{dir, "--yes", "--no-install"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "must be empty") {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{}" {
		t.Fatal("existing project was modified")
	}
	if err := renamePackage(dir, "My App"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "my-app") {
		t.Fatal(string(data))
	}
}

func TestInitSeparatesMCPFromScrollPackage(t *testing.T) {
	var archive bytes.Buffer
	gzipWriter := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gzipWriter)
	data, err := os.ReadFile("../../examples/static-web/scroll.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err = tw.WriteHeader(&tar.Header{Name: "scroll.yaml", Size: int64(len(data)), Mode: 0644}); err != nil {
		t.Fatal(err)
	}
	if _, err = tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err = gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	layer := content.NewDescriptorFromBytes("application/vnd.druid.template.source.v1.tar+gzip", archive.Bytes())
	manifest, err := json.Marshal(v1.Manifest{ArtifactType: "application/vnd.druid.template.v1", Layers: []v1.Descriptor{layer}})
	if err != nil {
		t.Fatal(err)
	}
	descriptor := content.NewDescriptorFromBytes(v1.MediaTypeImageManifest, manifest)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/v2/druid-team/template-static-web/"
		d, body := descriptor, manifest
		switch r.URL.Path {
		case prefix + "manifests/latest", prefix + "manifests/" + descriptor.Digest.String():
		case prefix + "blobs/" + layer.Digest.String():
			d, body = layer, archive.Bytes()
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", d.MediaType)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Header().Set("Docker-Content-Digest", d.Digest.String())
		w.Write(body)
	}))
	defer server.Close()
	t.Setenv("DRUID_REGISTRY_HOST", strings.TrimPrefix(server.URL, "http://"))
	t.Setenv("DRUID_REGISTRY_PLAIN_HTTP", "true")
	t.Setenv("CODEX_HOME", t.TempDir())
	dir := t.TempDir()
	cmd := newInitCommand()
	cmd.SetArgs([]string{dir, "--template", "static-web", "--mcp", "codex", "--yes"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, ".codex/config.toml")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "scroll"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "scroll.yaml" {
		t.Fatal(entries, err)
	}
}
