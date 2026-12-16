package templates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
)

func fixture(t *testing.T, name string, kind byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	w := tar.NewWriter(gz)
	if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Mode: 0755}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDownload(t *testing.T) {
	ctx := t.Context()
	store := memory.New()
	push := func(kind string, data []byte) v1.Descriptor {
		d := content.NewDescriptorFromBytes(kind, data)
		if err := store.Push(ctx, d, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		return d
	}
	layer := push(layerType, fixture(t, "sub/build.sh", tar.TypeReg))
	for _, kind := range []string{artifactType, "application/vnd.druid.scroll"} {
		manifest, _ := json.Marshal(v1.Manifest{ArtifactType: kind, Layers: []v1.Descriptor{layer}})
		desc := push(v1.MediaTypeImageManifest, manifest)
		if err := store.Tag(ctx, desc, "latest"); err != nil {
			t.Fatal(err)
		}
		dest := t.TempDir()
		digest, err := Download(ctx, store, "latest", dest)
		if kind != artifactType {
			if err == nil {
				t.Fatal("accepted a Scroll")
			}
			continue
		}
		if err != nil || digest != desc.Digest.String() {
			t.Fatal(digest, err)
		}
		if _, err := os.Stat(filepath.Join(dest, "sub/build.sh")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRejectUnsafePathsAndLinks(t *testing.T) {
	for _, name := range []string{"../outside", "/root", "./.git/config", "a\\..\\b"} {
		if err := extract(fixture(t, name, tar.TypeReg), t.TempDir()); err == nil {
			t.Fatal(name)
		}
	}
	for _, kind := range []byte{tar.TypeSymlink, tar.TypeLink, tar.TypeFifo} {
		if err := extract(fixture(t, "alias", kind), t.TempDir()); err == nil {
			t.Fatal(kind)
		}
	}
}

func TestReferences(t *testing.T) {
	for input, want := range map[string]string{"starter": "registry.test/druid-team/template-starter:latest", "game:1.0": "registry.test/druid-team/template-game:1.0", "example.org/custom/api": "example.org/custom/api:latest"} {
		ref, _, err := Resolve("registry.test", input)
		if err != nil || ref.String() != want {
			t.Fatal(input, ref, err)
		}
	}
	if _, _, err := Resolve("registry.test", "unknown"); err == nil {
		t.Fatal("unknown template")
	}
}
