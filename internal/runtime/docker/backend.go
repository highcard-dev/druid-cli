package docker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/docker/docker/client"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

type Backend struct {
	gateMu                  sync.Mutex
	client                  *client.Client
	procedureStatusObserver ports.ProcedureStatusObserver
	config                  Config
	mu                      sync.Mutex
	containers              map[string]string
}

type Config struct {
	StateDir     string
	WorkerImage  string
	Network      string
	Storage      string
	BindRoot     string
	VolumePrefix string
}

func (c Config) WithDefaults() Config {
	if c.WorkerImage == "" {
		c.WorkerImage = os.Getenv("DRUID_DOCKER_WORKER_IMAGE")
	}
	if c.Network == "" {
		c.Network = os.Getenv("DRUID_DOCKER_NETWORK")
	}
	if c.Storage == "" {
		c.Storage = os.Getenv("DRUID_DOCKER_STORAGE")
	}
	if c.Storage == "" {
		c.Storage = StorageVolume
	}
	if c.BindRoot == "" {
		c.BindRoot = os.Getenv("DRUID_DOCKER_BIND_ROOT")
	}
	if c.VolumePrefix == "" {
		c.VolumePrefix = os.Getenv("DRUID_DOCKER_VOLUME_PREFIX")
	}
	if c.VolumePrefix == "" {
		c.VolumePrefix = "druid"
	}
	return c
}

func New(observer ports.ProcedureStatusObserver) (*Backend, error) {
	return NewWithConfig(Config{}, observer)
}

func NewWithConfig(config Config, observer ports.ProcedureStatusObserver) (*Backend, error) {
	if observer == nil {
		return nil, fmt.Errorf("procedure status observer is required")
	}
	config = config.WithDefaults()
	if config.Storage != StorageVolume && config.Storage != StorageBind {
		return nil, fmt.Errorf("unknown docker storage %q", config.Storage)
	}
	if config.Storage == StorageBind {
		if config.BindRoot == "" {
			return nil, fmt.Errorf("docker bind root is required when docker storage is bind")
		}
		if !filepath.IsAbs(config.BindRoot) {
			return nil, fmt.Errorf("docker bind root must be absolute: %s", config.BindRoot)
		}
	}
	if config.Storage == StorageBind && config.StateDir != "" {
		private, err := filepath.Abs(filepath.Join(config.StateDir, "private"))
		if err != nil {
			return nil, err
		}
		bind := filepath.Clean(config.BindRoot)
		if pathContains(bind, private) || pathContains(private, bind) {
			return nil, fmt.Errorf("docker bind root must be separate from daemon private state")
		}
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &Backend{
		client:                  cli,
		procedureStatusObserver: observer,
		config:                  config,
		containers:              map[string]string{},
	}, nil
}

func (b *Backend) Name() string {
	return "docker"
}

func (b *Backend) RootRef(id string, _ string) string {
	root, err := b.config.RuntimeRootRef(id)
	if err != nil {
		return id
	}
	return root
}

func pathContains(parent, candidate string) bool {
	rel, err := filepath.Rel(parent, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
