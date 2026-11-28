package domain

import (
	"errors"
	"time"
)

var (
	ErrRuntimeScrollNotFound      = errors.New("runtime scroll not found")
	ErrRuntimeScrollAlreadyExists = errors.New("runtime scroll already exists")
)

type RuntimeScrollStatus string

const (
	RuntimeScrollStatusCreated RuntimeScrollStatus = "created"
	RuntimeScrollStatusRunning RuntimeScrollStatus = "running"
	RuntimeScrollStatusStopped RuntimeScrollStatus = "stopped"
	RuntimeScrollStatusError   RuntimeScrollStatus = "error"
	RuntimeScrollStatusDeleted RuntimeScrollStatus = "deleted"
)

// Pending is persisted before a worker can mutate the volume; only its
// successful result confirms the installed release. Missing state is unconfirmed.
type InstalledReleaseState string

const (
	InstalledReleasePending InstalledReleaseState = "pending"
	InstalledReleaseReady   InstalledReleaseState = "ready"
)

type RuntimeScroll struct {
	InstalledReleaseState InstalledReleaseState    `json:"-"`
	ID                    string                   `json:"id"`
	OwnerID               string                   `json:"owner_id,omitempty"`
	Artifact              string                   `json:"artifact"`
	ArtifactDigest        string                   `json:"artifact_digest,omitempty"`
	Root                  string                   `json:"root"`
	ScrollName            string                   `json:"scroll_name"`
	ScrollYAML            string                   `json:"-"`
	Status                RuntimeScrollStatus      `json:"status"`
	LastError             string                   `json:"last_error,omitempty"`
	Routing               []RuntimeRouteAssignment `json:"routing,omitempty"`
	UIPackages            RuntimeUIPackages        `json:"ui_packages,omitempty"`
	CreatedAt             time.Time                `json:"created_at"`
	UpdatedAt             time.Time                `json:"updated_at"`
	Procedures            ProcedureStatusMap       `json:"procedures,omitempty"`
	ReservedPorts         []Port                   `json:"reserved_ports,omitempty"`
}

type RuntimeState struct {
	Scrolls map[string]*RuntimeScroll `json:"scrolls"`
}

type RuntimeRoutingTarget struct {
	ReadinessGated bool              `json:"readiness_gated,omitempty"`
	Name           string            `json:"name"`
	Procedure      string            `json:"procedure"`
	PortName       string            `json:"port_name"`
	Port           int               `json:"port"`
	Protocol       string            `json:"protocol"`
	Namespace      string            `json:"namespace,omitempty"`
	ServiceName    string            `json:"service_name"`
	Selector       map[string]string `json:"selector,omitempty"`
}

type RuntimeRouteAssignment struct {
	Name       string `json:"name"`
	PortName   string `json:"port_name,omitempty"`
	Host       string `json:"host,omitempty"`
	ExternalIP string `json:"external_ip,omitempty"`
	PublicPort int    `json:"public_port,omitempty"`
	URL        string `json:"url,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
}

type RuntimeUIPackageScope string

const (
	RuntimeUIPackageScopePrivate RuntimeUIPackageScope = "private"
	RuntimeUIPackageScopePublic  RuntimeUIPackageScope = "public"
)

type RuntimeUIPackages map[RuntimeUIPackageScope]RuntimeUIPackage

type RuntimeUIPackage struct {
	URL        string    `json:"url"`
	Path       string    `json:"path"`
	OpenUIURL  string    `json:"openui_url"`
	OpenUIPath string    `json:"openui_path"`
	UpdatedAt  time.Time `json:"updated_at"`
}
