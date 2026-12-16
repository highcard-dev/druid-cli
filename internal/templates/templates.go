// Package templates downloads source trees, independently of deployable Scrolls.
package templates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry"
)

const artifactType = "application/vnd.druid.template.v1"
const layerType = "application/vnd.druid.template.source.v1.tar+gzip"

type Example struct {
	Name, Description string
	Node              bool
}

var Examples = []Example{
	{"starter", "Browser app with a Rust guest", true},
	{"game", "Canvas game", true},
	{"platform", "Druid workspace UI", true},
	{"starter-client", "Standalone Rust guest", true},
	{"custom-wit", "Custom host interfaces", true},
	{"static-web", "Static website served by a Scroll", false},
	{"shared-counter", "Shared realtime counter with a public HTTP route", false},
}

func Resolve(host, input string) (registry.Reference, Example, error) {
	var example Example
	if !strings.Contains(input, "/") {
		name, version, tagged := strings.Cut(input, ":")
		for _, e := range Examples {
			if name == e.Name {
				example = e
				break
			}
		}
		if example.Name == "" {
			return registry.Reference{}, example, fmt.Errorf("unknown template %q (see druid templates list)", name)
		}
		if !tagged {
			version = "latest"
		}
		input = host + "/druid-team/template-" + name + ":" + version
	}
	ref, err := registry.ParseReference(input)
	if err == nil && ref.Reference == "" {
		ref.Reference = "latest"
	}
	return ref, example, err
}

func Download(ctx context.Context, repo oras.ReadOnlyTarget, ref string, dest string) (string, error) {
	desc, data, err := oras.FetchBytes(ctx, repo, ref, oras.DefaultFetchBytesOptions)
	if err != nil {
		return "", fmt.Errorf("fetch template manifest: %w", err)
	}
	var m v1.Manifest
	if err = json.Unmarshal(data, &m); err != nil {
		return "", err
	}
	if desc.MediaType != v1.MediaTypeImageManifest || m.ArtifactType != artifactType || len(m.Layers) != 1 || m.Layers[0].MediaType != layerType {
		return "", fmt.Errorf("expected a Druid v1 project template")
	}
	layer := m.Layers[0]
	if layer.Size <= 0 || layer.Size > 32<<20 {
		return "", fmt.Errorf("invalid template layer size %d", layer.Size)
	}
	archive, err := content.FetchAll(ctx, repo, layer)
	if err != nil {
		return "", err
	}
	return desc.Digest.String(), extract(archive, dest)
}

// Extract only regular files in a private staging directory. Never follow archive links.
func extract(data []byte, dir string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer gz.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	stream := &io.LimitedReader{R: gz, N: 128 << 20}
	tr := tar.NewReader(stream)
	files := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if name == "." || name == "" {
			if h.Typeflag == tar.TypeDir {
				continue
			}
			return fmt.Errorf("empty file name")
		}
		name = strings.TrimSuffix(name, "/")
		path, err := filepath.Localize(name)
		if err != nil || strings.Contains(name, "\\") || strings.Contains("/"+strings.ToLower(name)+"/", "/.git/") {
			return fmt.Errorf("unsafe template path %q", name)
		}
		if h.Typeflag == tar.TypeDir {
			if err := root.MkdirAll(path, 0755); err != nil {
				return err
			}
			continue
		}
		if h.Typeflag != tar.TypeReg || files >= 10000 {
			return fmt.Errorf("unsupported template entry %q", name)
		}
		if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644|os.FileMode(h.Mode)&0111)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		files++
	}
	if _, err = io.Copy(io.Discard, stream); err != nil {
		return err
	}
	if files == 0 || stream.N == 0 {
		return fmt.Errorf("empty or oversized template")
	}
	return nil
}
