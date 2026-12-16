package templates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"testing"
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
