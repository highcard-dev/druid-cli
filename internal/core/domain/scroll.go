package domain

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	semver "github.com/Masterminds/semver/v3"
	"github.com/highcard-dev/druid-cli/internal/utils/logger"
	"go.uber.org/zap"
	"gopkg.in/yaml.v2"
)

type RunMode string

const (
	RunModeAlways     RunMode = "always"     //default
	RunModeOnce       RunMode = "once"       //runs only once
	RunModeRestart    RunMode = "restart"    //restarts on failure
	RunModePersistent RunMode = "persistent" //restarts on failure and on program restart
)

type Chunks struct {
	Name       string    `yaml:"name"`
	Path       string    `yaml:"path"`
	SkipUpdate bool      `yaml:"skip_update,omitempty" json:"skip_update,omitempty"`
	Chunks     []*Chunks `yaml:"chunks,omitempty" json:"chunks,omitempty"`
}

const PrivatePort = "private"

type Port struct {
	Visibility  string `yaml:"visibility,omitempty" json:"visibility,omitempty" jsonschema:"enum=public,enum=private,description=Public by default. Private ports require a fixed local port."`
	Port        int    `yaml:"port" json:"port"`
	Protocol    string `yaml:"protocol" json:"protocol"`
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

type AugmentedPort struct {
	Port
	ColdstarterHandler string            `json:"-"`
	ColdstarterVars    map[string]string `json:"-"`
	InactiveSince      time.Time         `json:"inactive_since"`
	InactiveSinceSec   uint              `json:"inactive_since_sec"`
	Open               bool              `json:"open"`
}

type File struct {
	Secrets     []SecretDeclaration               `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	Name        string                            `yaml:"name" json:"name"`
	Desc        string                            `yaml:"desc" json:"desc"`
	PullChannel map[string]string                 `yaml:"pull_channel" json:"pull_channel"`
	Version     *semver.Version                   `yaml:"version" json:"version"`
	AppVersion  string                            `yaml:"app_version" json:"app_version"` //don't make this a semver, it's not allways
	Serve       string                            `yaml:"serve" json:"serve"`
	Ports       []Port                            `yaml:"ports" json:"ports"`
	Commands    map[string]*CommandInstructionSet `yaml:"commands" json:"commands"`
	Chunks      []*Chunks                         `yaml:"chunks" json:"chunks"`
	Volumes     map[string]Volume                 `yaml:"volumes,omitempty" json:"volumes,omitempty"`
	UI          *UIPackageDeclaration             `yaml:"ui,omitempty" json:"ui,omitempty"`
}

type Volume struct {
	Size   string    `yaml:"size" json:"size"`
	Chunks []*Chunks `yaml:"chunks,omitempty" json:"chunks,omitempty"`
}

var volumeNamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func ValidVolumeName(name string) bool {
	return volumeNamePattern.MatchString(name)
}

type UIPackageDeclaration struct {
	Volume       string        `yaml:"volume,omitempty" json:"volume,omitempty"`
	BuildCommand string        `yaml:"buildcommand,omitempty" json:"buildcommand,omitempty"`
	WASM         string        `yaml:"wasm" json:"wasm"`
	Assets       []string      `yaml:"assets,omitempty" json:"assets,omitempty"`
	Appearance   *UIAppearance `yaml:"appearance,omitempty" json:"appearance,omitempty"`
}

// UIAppearance is App-level branding applied by an owner when publishing a bundle.
type UIAppearance struct {
	AccentColor string `yaml:"accentColor,omitempty" json:"accentColor,omitempty"`
	Icon        string `yaml:"icon,omitempty" json:"icon,omitempty"`
	Wallpaper   string `yaml:"wallpaper,omitempty" json:"wallpaper,omitempty"`
}

var accentColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (appearance UIAppearance) Validate() error {
	if appearance.AccentColor != "" && !accentColorPattern.MatchString(appearance.AccentColor) {
		return fmt.Errorf("ui.appearance.accentColor must be a six-digit hex color")
	}
	for _, image := range []struct{ field, file string }{
		{"icon", appearance.Icon}, {"wallpaper", appearance.Wallpaper},
	} {
		if image.file != "" && (!fs.ValidPath(image.file) || strings.ContainsRune(image.file, '\\') ||
			!strings.EqualFold(path.Ext(image.file), ".png")) {
			return fmt.Errorf("ui.appearance.%s must be a relative PNG path", image.field)
		}
	}
	return nil
}

// Legacy pairs cannot be interpreted as self-contained UI artifacts.
func (d *UIPackageDeclaration) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var fields map[string]interface{}
	if err := unmarshal(&fields); err != nil {
		return err
	}
	if _, legacy := fields["openui"]; legacy {
		return fmt.Errorf("ui.openui is no longer supported; rebuild with --document and declare only wasm")
	}
	type plain UIPackageDeclaration
	return unmarshal((*plain)(d))
}

func (d *UIPackageDeclaration) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if _, legacy := fields["openui"]; legacy {
		return fmt.Errorf("ui.openui is no longer supported; rebuild with --document and declare only wasm")
	}
	type plain UIPackageDeclaration
	return json.Unmarshal(data, (*plain)(d))
}

type Scroll struct {
	File
	scrollDir string
}

type ProcedureType string

const (
	ProcedureTypeContainer ProcedureType = "container"
	ProcedureTypeSignal    ProcedureType = "signal"
)

type Procedure struct {
	Readiness         *ReadinessProbe         `yaml:"readiness,omitempty" json:"readiness,omitempty" jsonschema:"Optional application readiness check on the final serving container."`
	RuntimeSecretName string                  `yaml:"-" json:"-"`
	RuntimeSecretKeys []string                `yaml:"-" json:"-"`
	RuntimeIdentity   *RuntimeCommandIdentity `yaml:"-" json:"-"`
	Type              ProcedureType           `yaml:"type,omitempty" json:"type,omitempty" jsonschema:"Procedure kind; omitted means container."`
	Id                *string                 `yaml:"id,omitempty" json:"id,omitempty" jsonschema:"Optional unique procedure identifier, not name. Omission uses command.index."`
	IgnoreFailure     bool                    `yaml:"ignore_failure" json:"ignore_failure"`
	Image             string                  `yaml:"image,omitempty" json:"image,omitempty" jsonschema:"Container image, required for container procedures."`
	Replicas          *int32                  `yaml:"replicas,omitempty" json:"replicas,omitempty" jsonschema:"Desired StatefulSet pod count on the final container of a persistent command. Defaults to one. Docker runs one replica and warns if another count is requested."`
	Command           []string                `yaml:"command,omitempty" json:"command,omitempty" jsonschema:"Executable and arguments as a string array, not a command string. For shell syntax, explicitly invoke sh -c."`
	WorkingDir        string                  `yaml:"working_dir,omitempty" json:"working_dir,omitempty"`
	Env               map[string]string       `yaml:"env,omitempty" json:"env,omitempty" jsonschema:"Environment variables as a string-to-string map."`
	ExpectedPorts     []ExpectedPort          `yaml:"expectedPorts,omitempty" json:"expectedPorts,omitempty" jsonschema:"References existing deployment port names; this does not declare or expose new ports."`
	Mounts            []Mount                 `yaml:"mounts,omitempty" json:"mounts,omitempty" jsonschema:"Mount deployment data into a container; sub_path is relative to deployment data, not a host path."`
	Target            string                  `yaml:"target,omitempty" json:"target,omitempty" jsonschema:"Existing procedure identifier to signal; required for signal procedures."`
	Signal            string                  `yaml:"signal,omitempty" json:"signal,omitempty" jsonschema:"Signal to send, e.g. SIGTERM; required for signal procedures."`
	TTY               bool                    `yaml:"tty,omitempty" json:"tty,omitempty"`

	Mode string      `yaml:"mode,omitempty" json:"-"`
	Wait interface{} `yaml:"wait,omitempty" json:"-"`
	Data interface{} `yaml:"data,omitempty" json:"-"`
}

func (p *Procedure) Kind() ProcedureType {
	if p.Type == "" {
		return ProcedureTypeContainer
	}
	return p.Type
}

func (p *Procedure) IsContainer() bool {
	return p.Kind() == ProcedureTypeContainer
}

func (p *Procedure) IsSignal() bool {
	return p.Kind() == ProcedureTypeSignal
}

func ProcedureName(commandName string, idx int, procedure *Procedure) string {
	name := fmt.Sprintf("%s.%d", commandName, idx)
	if procedure != nil && procedure.Id != nil {
		name = *procedure.Id
	}
	return name
}

func (p *Procedure) hasContainerFields() bool {
	return p.Image != "" ||
		len(p.Command) > 0 ||
		p.WorkingDir != "" ||
		len(p.Env) > 0 ||
		len(p.ExpectedPorts) > 0 ||
		len(p.Mounts) > 0 ||
		p.TTY
}

type Mount struct {
	Volume   string `yaml:"volume,omitempty" json:"volume,omitempty"`
	Path     string `yaml:"path" json:"path"`
	SubPath  string `yaml:"sub_path,omitempty" json:"sub_path,omitempty"`
	ReadOnly bool   `yaml:"read_only,omitempty" json:"read_only,omitempty"`
}

type ExpectedPort struct {
	Name             string `yaml:"name" json:"name"`
	KeepAliveTraffic string `yaml:"keepAliveTraffic,omitempty" json:"keepAliveTraffic,omitempty"`
}

type TrafficThreshold struct {
	Bytes  uint64
	Window time.Duration
}

type RuntimePortStatus struct {
	Readiness        *PortReadiness `json:"readiness,omitempty"`
	Name             string         `json:"name"`
	Procedure        string         `json:"procedure"`
	Port             int            `json:"port"`
	Protocol         string         `json:"protocol"`
	Bound            bool           `json:"bound"`
	HostIP           string         `json:"host_ip,omitempty"`
	HostPort         int            `json:"host_port,omitempty"`
	Traffic          bool           `json:"traffic"`
	TrafficBytes     *uint64        `json:"traffic_bytes,omitempty"`
	RXBytes          *uint64        `json:"rx_bytes,omitempty"`
	TXBytes          *uint64        `json:"tx_bytes,omitempty"`
	KeepAliveTraffic string         `json:"keepAliveTraffic,omitempty"`
	TrafficWindow    string         `json:"traffic_window,omitempty"`
	TrafficOK        *bool          `json:"traffic_ok,omitempty"`
	LastActivityAt   *time.Time     `json:"last_activity_at,omitempty"`
	Source           string         `json:"source"`
}

var trafficThresholdPattern = regexp.MustCompile(`(?i)^([0-9]+)(b|kb|mb|gb)/(.+)$`)

func ParseKeepAliveTraffic(value string) (*TrafficThreshold, error) {
	if value == "" {
		return nil, nil
	}
	matches := trafficThresholdPattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(matches) != 4 {
		return nil, fmt.Errorf("invalid keepAliveTraffic %q, expected format like 10kb/5m", value)
	}
	amount, err := strconv.ParseUint(matches[1], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid keepAliveTraffic amount %q: %w", matches[1], err)
	}
	switch strings.ToLower(matches[2]) {
	case "kb":
		amount *= 1000
	case "mb":
		amount *= 1000 * 1000
	case "gb":
		amount *= 1000 * 1000 * 1000
	}
	window, err := time.ParseDuration(matches[3])
	if err != nil || window <= 0 {
		return nil, fmt.Errorf("invalid keepAliveTraffic window %q", matches[3])
	}
	return &TrafficThreshold{Bytes: amount, Window: window}, nil
}

type CommandInstructionSet struct {
	Identity   *CommandIdentity `yaml:"identity,omitempty" json:"identity,omitempty"`
	Procedures []*Procedure     `yaml:"procedures" json:"procedures" jsonschema:"One or more procedures. Container procedures require image; signal procedures require target and signal."`
	Needs      []string         `yaml:"needs,omitempty" json:"needs,omitempty" jsonschema:"Existing command names to schedule as dependencies."`
	Run        RunMode          `yaml:"run,omitempty" json:"run,omitempty" jsonschema:"Scheduling mode, NOT a shell command. Omitted means always; persistent survives daemon restart."`
}

var ErrScrollDoesNotExist = fmt.Errorf("scroll does not exist")

func NewScroll(scrollDir string) (*Scroll, error) {

	filePath := scrollDir + "/scroll.yaml"

	yamlFile, err := os.Open(filePath)
	// if we os.Open returns an error then handle it
	if err != nil {
		if os.IsNotExist(err) {
			logger.Log().Warn("scroll.yaml does not exist", zap.String("path", filePath))
			return nil, ErrScrollDoesNotExist
		}
		return nil, fmt.Errorf("failed to open scroll.yaml - %w", err)
	}
	defer yamlFile.Close()
	file, err := io.ReadAll(yamlFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read scroll.yaml - %w", err)
	}
	scroll := Scroll{
		scrollDir: scrollDir,
	}
	if _, err = scroll.ParseFile(file); err != nil {
		return nil, err
	}
	return &scroll, nil
}

func NewScrollFromBytes(scrollDir string, file []byte) (*Scroll, error) {
	scroll := Scroll{
		scrollDir: scrollDir,
	}
	if _, err := scroll.ParseFile(file); err != nil {
		return nil, err
	}
	return &scroll, nil
}

func (sc *Scroll) ParseFile(file []byte) (*Scroll, error) {
	expandedInput, declarations, err := separateSecretDeclarations(file)
	if err != nil {
		return nil, err
	}
	var f File
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(expandedInput))), &f); err != nil {
		return nil, err
	}
	f.Secrets = declarations

	sc.File = f
	return sc, nil
}

func (sc *Scroll) Validate(strict bool) error {
	if sc.Name == "" {
		return fmt.Errorf("scroll name is required")
	}
	if sc.Desc == "" {
		return fmt.Errorf("scroll description is required")
	}
	if sc.Version == nil {
		return fmt.Errorf("scroll version is required")
	}
	if sc.AppVersion == "" {
		return fmt.Errorf("scroll app_version is required")
	}
	if len(sc.Commands) == 0 {
		return fmt.Errorf("scroll commands are required")
	}
	if sc.Serve != "" {
		if _, ok := sc.Commands[sc.Serve]; !ok {
			return fmt.Errorf("scroll serve command %s is not defined", sc.Serve)
		}
	}
	for name, volume := range sc.Volumes {
		if !ValidVolumeName(name) {
			return fmt.Errorf("invalid volume name %q", name)
		}
		if strings.TrimSpace(volume.Size) == "" {
			return fmt.Errorf("size is required for volume %q", name)
		}
	}
	if ui := sc.UI; ui != nil {
		if ui.BuildCommand != "" && sc.Commands[ui.BuildCommand] == nil {
			return fmt.Errorf("unknown UI build command %q", ui.BuildCommand)
		}
		if ui.Volume != "" {
			if _, exists := sc.Volumes[ui.Volume]; !exists {
				return fmt.Errorf("unknown UI volume %q", ui.Volume)
			}
		}
		if path.Ext(ui.WASM) != ".wasm" {
			return fmt.Errorf("ui.wasm must point to a WASM entry point")
		}
		if ui.Appearance != nil {
			if err := ui.Appearance.Validate(); err != nil {
				return err
			}
		}
		seen := map[string]bool{}
		for _, name := range append([]string{ui.WASM}, ui.Assets...) {
			if !fs.ValidPath(name) || name == "." || seen[name] || strings.ContainsRune(name, '\\') {
				return fmt.Errorf("invalid or duplicate UI file %q", name)
			}
			seen[name] = true
		}
	}

	ids := make(map[string]bool)
	portsByName := make(map[string]bool, len(sc.Ports))
	for _, port := range sc.Ports {
		switch port.Visibility {
		case "", "public":
		case PrivatePort:
			if port.Port < 1 || port.Port > 65535 {
				return fmt.Errorf("private port %s requires a fixed port between 1 and 65535", port.Name)
			}
		default:
			return fmt.Errorf("unsupported visibility %q for port %s", port.Visibility, port.Name)
		}
		protocol := strings.ToLower(strings.TrimSpace(port.Protocol))
		if port.Port == 0 && (protocol == "http" || protocol == "https") {
			return fmt.Errorf("port %s uses %s and requires a fixed port", port.Name, protocol)
		}
		if port.Name != "" {
			portsByName[port.Name] = true
		}
	}
	secretKeys := make(map[string]bool, len(sc.Secrets))
	for _, d := range sc.Secrets {
		if !ValidSecretKey(d.Name) || secretKeys[d.Name] {
			return fmt.Errorf("invalid, reserved or duplicate secret name %q", d.Name)
		}
		if d.Default != nil && strings.ContainsRune(*d.Default, 0) {
			return fmt.Errorf("default for %s contains NUL", d.Name)
		}
		secretKeys[d.Name] = true
	}
	for cmd, cis := range sc.Commands {
		if cmd == "" {
			return fmt.Errorf("command name is required")
		}
		if cis == nil {
			return fmt.Errorf("command instruction set is required")
		}
		if cis.Identity != nil {
			for _, permission := range cis.Identity.Permissions {
				if !ValidCommandPermission(permission) {
					return fmt.Errorf("command %s requests unknown identity permission %q", cmd, permission)
				}
			}
		}
		if len(cis.Procedures) == 0 {
			return fmt.Errorf("command procedures are required")
		}
		for idx, p := range cis.Procedures {
			if p == nil {
				return fmt.Errorf("procedure is required")
			}
			if p.Replicas != nil {
				if cis.Run != RunModePersistent || idx != len(cis.Procedures)-1 || !p.IsContainer() {
					return fmt.Errorf("replicas requires the final container procedure of a persistent command")
				}
				if *p.Replicas < 0 {
					return fmt.Errorf("replicas cannot be negative")
				}
			}
			if p.Mode != "" {
				return fmt.Errorf("procedure field mode is unsupported; use type: container or type: signal")
			}
			if p.Wait != nil {
				return fmt.Errorf("procedure field wait is unsupported")
			}
			if p.Data != nil {
				return fmt.Errorf("procedure field data is unsupported; use container command fields or type: signal")
			}
			if p.Readiness != nil {
				if cis.Run != RunModePersistent || idx != len(cis.Procedures)-1 || p.IsSignal() {
					return fmt.Errorf("readiness requires the final serving container of a persistent command")
				}
				if _, err := p.Readiness.Resolve(p, sc.Ports); err != nil {
					return fmt.Errorf("command %s: %w", cmd, err)
				}
				if err := validateReadinessWake(cis, p); err != nil {
					return fmt.Errorf("command %s: %w", cmd, err)
				}
			}
			switch p.Kind() {
			case ProcedureTypeContainer:
				for key := range p.Env {
					if secretKeys[key] {
						return fmt.Errorf("procedure env conflicts with deployment secret %s", key)
					}
				}
				if p.Image == "" {
					return fmt.Errorf("container procedure image is required")
				}
				if p.Target != "" || p.Signal != "" {
					return fmt.Errorf("container procedure cannot set target or signal; use type: signal")
				}
				mountPaths := map[string]bool{}
				for _, mount := range p.Mounts {
					if sc.Volumes != nil || mount.Volume != "" {
						if _, exists := sc.Volumes[mount.Volume]; !exists {
							return fmt.Errorf("mount %s references undeclared volume %q", mount.Path, mount.Volume)
						}
					}
					if mount.Path == "" {
						return fmt.Errorf("mount path is required")
					}
					if !filepath.IsAbs(mount.Path) {
						return fmt.Errorf("mount path %s must be absolute", mount.Path)
					}
					if mountPaths[mount.Path] {
						return fmt.Errorf("mount path %s is duplicated", mount.Path)
					}
					mountPaths[mount.Path] = true
					if mount.SubPath == "" {
						continue
					}
					if filepath.IsAbs(mount.SubPath) {
						return fmt.Errorf("mount sub_path %s must be relative", mount.SubPath)
					}
					clean := filepath.Clean(mount.SubPath)
					if clean == ".." || strings.HasPrefix(clean, "../") {
						return fmt.Errorf("mount sub_path %s escapes runtime root", mount.SubPath)
					}
				}
				for _, expectedPort := range p.ExpectedPorts {
					if expectedPort.Name == "" {
						return fmt.Errorf("expected port name is required")
					}
					if !portsByName[expectedPort.Name] {
						return fmt.Errorf("expected port %s is not defined in top-level ports", expectedPort.Name)
					}
					if _, err := ParseKeepAliveTraffic(expectedPort.KeepAliveTraffic); err != nil {
						return err
					}
				}
			case ProcedureTypeSignal:
				if p.Target == "" {
					return fmt.Errorf("signal procedure target is required")
				}
				if p.Signal == "" {
					return fmt.Errorf("signal procedure signal is required")
				}
				if p.hasContainerFields() {
					return fmt.Errorf("signal procedure cannot set container fields")
				}
			default:
				return fmt.Errorf("unsupported procedure type %q", p.Type)
			}
			if p.Id == nil {
				continue
			}
			if _, ok := ids[*p.Id]; ok {
				return fmt.Errorf("procedure id %s is not unique", *p.Id)
			}
			ids[*p.Id] = true
		}
	}
	//scan for files in sc.scrollDir
	if sc.scrollDir == "" {
		return nil
	}
	entries, err := os.ReadDir(sc.scrollDir)
	if err != nil {
		if !strict && os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read scroll directory - %w", err)
	}
	if strict && sc.Volumes != nil {
		data, err := os.ReadDir(filepath.Join(sc.scrollDir, ScrollDataDir))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		for _, entry := range data {
			if _, declared := sc.Volumes[entry.Name()]; !declared || !entry.IsDir() {
				return fmt.Errorf("packaged data must be under a declared volume: data/%s", entry.Name())
			}
		}
	}
	for _, entry := range entries {
		var found = false
		for fileName := range ScrollFiles {
			if entry.Name() == fileName {
				found = true
				break
			}
		}
		if !found {
			if !strict {
				logger.Log().Warn("Directory contains file that is not defined in ScrollFiles", zap.String("file", entry.Name()))
			} else {
				return fmt.Errorf("directory contains file that is not defined in ScrollFiles: %s", entry.Name())
			}
		}
	}

	return nil
}

func (sc *Scroll) CanColdStart() bool {
	return len(sc.Ports) != 0
}

func (sc *Scroll) GetColdStartPorts() []Port {
	return sc.Ports
}

const ScrollDataDir = "data"

// DataLoadedMarkerFile is created under the scroll data directory after a successful
// registry pull of scroll-data layers (e.g. from coldstarter OnBeforeFinish).
const DataLoadedMarkerFile = ".data-loaded"

var ScrollFiles = map[string]ArtifactType{
	"update":                            ArtifactTypeScrollFs,
	"scroll.yaml":                       ArtifactTypeScrollFs,
	"public":                            ArtifactTypeScrollFs,
	"private":                           ArtifactTypeScrollFs,
	"packet_handler":                    ArtifactTypeScrollFs,
	"scroll-config.yml.scroll_template": ArtifactTypeScrollFs,
	"data":                              ArtifactTypeScrollData,
	".meta":                             ArtifactTypeScrollFs,
}
