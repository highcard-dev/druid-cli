package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"gopkg.in/yaml.v2"
	yamlv3 "gopkg.in/yaml.v3"
)

type SecretDeclaration struct {
	Name        string  `yaml:"name" json:"name"`
	Description string  `yaml:"description,omitempty" json:"description,omitempty"`
	Default     *string `yaml:"default,omitempty" json:"default,omitempty"`
}

// Decode through interface values because yaml.v2 coerces numbers and booleans
// into strings when unmarshalling directly into a string field.
func (d *SecretDeclaration) UnmarshalYAML(decode func(any) error) error {
	var fields yaml.MapSlice
	if err := decode(&fields); err != nil {
		return errors.New("invalid secret declaration")
	}
	seen := map[string]bool{}
	for _, field := range fields {
		key, ok := field.Key.(string)
		if !ok || seen[key] {
			return errors.New("invalid or duplicate secret declaration field")
		}
		seen[key] = true
		value, ok := field.Value.(string)
		if !ok || strings.ContainsRune(value, 0) {
			return fmt.Errorf("secret declaration field %s must be a string without NUL", key)
		}
		switch key {
		case "name":
			d.Name = value
		case "description":
			d.Description = value
		case "default":
			d.Default = &value
		default:
			return errors.New("unknown secret declaration field")
		}
	}
	return nil
}

var secretKeyPattern = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

func ValidSecretKey(key string) bool {
	return secretKeyPattern.MatchString(key) && !strings.HasPrefix(key, "DRUID_")
}

func ResolveDeploymentSecrets(declarations []SecretDeclaration, overrides map[string]string) (map[string]string, []string) {
	out := make(map[string]string, len(declarations))
	var missing []string
	for _, d := range declarations {
		if v, ok := overrides[d.Name]; ok {
			out[d.Name] = v
		} else if d.Default != nil {
			out[d.Name] = *d.Default
		} else {
			missing = append(missing, d.Name)
		}
	}
	return out, missing
}

type DeploymentSecretBinding struct {
	DeploymentUID string `json:"deployment_uid"`
	Generation    int64  `json:"generation"`
	SourceName    string `json:"source_name,omitempty"`
}

// Only public declarations, command provenance and source metadata belong in
// the scroll store. The backend separately owns every override value.
type RuntimeSecretState struct {
	Binding          *DeploymentSecretBinding `json:"binding,omitempty"`
	Declarations     []SecretDeclaration      `json:"declarations"`
	ManifestCommands map[string]bool          `json:"manifest_commands,omitempty"`
}

func (s *RuntimeSecretState) AcceptManifest(file *File) {
	s.Declarations = append([]SecretDeclaration{}, file.Secrets...)
	s.ManifestCommands = nil
	if len(s.Declarations) > 0 {
		s.ManifestCommands = make(map[string]bool, len(file.Commands))
		for name := range file.Commands {
			s.ManifestCommands[name] = true
		}
	}
}

func (s RuntimeSecretState) WithoutCommand(name string) RuntimeSecretState {
	s.ManifestCommands = maps.Clone(s.ManifestCommands)
	delete(s.ManifestCommands, name)
	return s
}

// MarshalJSON publishes declaration metadata, including a known empty list.
func (r RuntimeScroll) MarshalJSON() ([]byte, error) {
	type wire RuntimeScroll
	var declarations *[]SecretDeclaration
	if r.Secrets.Declarations != nil && r.InstalledReleaseState == InstalledReleaseReady {
		declarations = &r.Secrets.Declarations
	}
	return json.Marshal(struct {
		wire
		Declarations *[]SecretDeclaration `json:"secret_declarations,omitempty"`
	}{wire(r), declarations})
}

// Parse the literal metadata before the legacy expansion of host env in Scroll
// documents. Otherwise a default containing ${...} could publish host data.
func separateSecretDeclarations(data []byte) ([]byte, []SecretDeclaration, error) {
	if !bytes.Contains(data, []byte("secrets")) {
		return data, nil, nil
	}
	var doc yamlv3.Node
	if err := yamlv3.Unmarshal(data, &doc); err != nil {
		return nil, nil, err
	}
	if len(doc.Content) == 0 {
		return data, nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yamlv3.MappingNode {
		return data, nil, nil
	}
	var declarations []SecretDeclaration
	var found bool
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "secrets" {
			continue
		}
		if found || root.Content[i+1].Kind != yamlv3.SequenceNode {
			return nil, nil, errors.New("secrets must be a single list of declarations")
		}
		found = true
		encoded, err := yamlv3.Marshal(root.Content[i+1])
		if err != nil {
			return nil, nil, errors.New("invalid secret declarations")
		}
		if err := yaml.Unmarshal(encoded, &declarations); err != nil {
			return nil, nil, err
		}
		root.Content[i+1] = &yamlv3.Node{Kind: yamlv3.SequenceNode, Tag: "!!seq", Style: yamlv3.FlowStyle}
	}
	if !found {
		return data, nil, nil
	}
	rest, err := yamlv3.Marshal(root)
	return rest, declarations, err
}
