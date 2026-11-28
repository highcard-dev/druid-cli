package domain

import (
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"
)

// ReadinessProbe describes admission of new connections to a serving procedure.
type ReadinessProbe struct {
	Kind                string `yaml:"kind" json:"kind" jsonschema:"Probe type: http or tcp."`
	Port                string `yaml:"port" json:"port"`
	Path                string `yaml:"path,omitempty" json:"path,omitempty"`
	InitialDelaySeconds int32  `yaml:"initialDelaySeconds,omitempty" json:"initialDelaySeconds,omitempty"`
	PeriodSeconds       *int32 `yaml:"periodSeconds,omitempty" json:"periodSeconds,omitempty"`
	TimeoutSeconds      *int32 `yaml:"timeoutSeconds,omitempty" json:"timeoutSeconds,omitempty"`
	SuccessThreshold    *int32 `yaml:"successThreshold,omitempty" json:"successThreshold,omitempty"`
	FailureThreshold    *int32 `yaml:"failureThreshold,omitempty" json:"failureThreshold,omitempty"`
}

type ProbeConfig struct {
	Kind, Path                                                                             string
	Port                                                                                   int
	InitialDelaySeconds, PeriodSeconds, TimeoutSeconds, SuccessThreshold, FailureThreshold int32
}

type PortReadiness struct {
	State      string    `json:"state"`
	Ready      int       `json:"ready"`
	Desired    int       `json:"desired"`
	Reason     string    `json:"reason,omitempty"`
	Generation string    `json:"generation,omitempty"`
	ObservedAt time.Time `json:"observed_at"`
}

func (p ReadinessProbe) Resolve(procedure *Procedure, ports []Port) (ProbeConfig, error) {
	value := func(v *int32, fallback int32) int32 {
		if v == nil {
			return fallback
		}
		return *v
	}
	c := ProbeConfig{Kind: p.Kind, Path: p.Path, InitialDelaySeconds: p.InitialDelaySeconds, PeriodSeconds: value(p.PeriodSeconds, 5), TimeoutSeconds: value(p.TimeoutSeconds, 2), SuccessThreshold: value(p.SuccessThreshold, 1), FailureThreshold: value(p.FailureThreshold, 3)}
	if c.InitialDelaySeconds < 0 || c.PeriodSeconds < 1 || c.TimeoutSeconds < 1 || c.TimeoutSeconds > c.PeriodSeconds || c.SuccessThreshold < 1 || c.FailureThreshold < 1 {
		return c, fmt.Errorf("invalid readiness timings or thresholds")
	}
	switch p.Kind {
	case "http":
		u, err := url.ParseRequestURI(p.Path)
		if err != nil || !strings.HasPrefix(p.Path, "/") || strings.HasPrefix(p.Path, "//") || u.IsAbs() || u.Host != "" || strings.ContainsAny(p.Path, "#\\") {
			return c, fmt.Errorf("readiness HTTP probe requires an absolute request path")
		}
	case "tcp":
		if p.Path != "" {
			return c, fmt.Errorf("readiness TCP probe cannot set path")
		}
	default:
		return c, fmt.Errorf("readiness kind must be http or tcp")
	}
	found := false
	for _, ep := range procedure.ExpectedPorts {
		for _, port := range ports {
			if ep.Name != port.Name {
				continue
			}
			switch strings.ToLower(port.Protocol) {
			case "", "http", "https", "tcp":
			default:
				return c, fmt.Errorf("readiness requires TCP application ports, got %s", port.Protocol)
			}
			if ep.Name == p.Port {
				found = true
				c.Port = port.Port
			}
		}
	}
	if p.Port == "" || !found {
		return c, fmt.Errorf("readiness port %q must be an expected port on the serving procedure", p.Port)
	}
	return c, nil
}

func (p *Procedure) isBuiltinWake() bool {
	return len(p.Command) > 0 && path.Base(p.Command[0]) == "druid-coldstarter"
}

// RoutablePorts keeps independent commands from taking a readiness-gated
// Service or Docker alias. Only a finite wake responder can publish the port
// before the serving procedure is admitted.
func (p *Procedure) RoutablePorts(gated map[string]bool, finite bool) []ExpectedPort {
	if len(gated) == 0 || p.Readiness != nil || (finite && p.isBuiltinWake()) {
		return p.ExpectedPorts
	}
	var ports []ExpectedPort
	for _, ep := range p.ExpectedPorts {
		if !gated[ep.Name] {
			ports = append(ports, ep)
		}
	}
	return ports
}

func validateReadinessWake(cmd *CommandInstructionSet, serving *Procedure) error {
	gated := make(map[string]bool, len(serving.ExpectedPorts))
	for _, port := range serving.ExpectedPorts {
		gated[port.Name] = true
	}
	for _, init := range cmd.Procedures[:len(cmd.Procedures)-1] {
		if init != nil && init.isBuiltinWake() && len(init.ExpectedPorts) > 0 && len(init.RoutablePorts(gated, false)) == 0 {
			return fmt.Errorf("druid-coldstarter cannot wait on a gated port during initialization; put the wake procedure in a separate finite command and declare it in needs")
		}
	}
	return nil
}

// A named port may be shared with a coldstarter command. Carry its admission
// policy through every phase, even when the wake listener is created first.
func ReadinessPorts(commands map[string]*CommandInstructionSet) map[string]bool {
	gated := map[string]bool{}
	for _, command := range commands {
		if command == nil {
			continue
		}
		for _, p := range command.Procedures {
			if p == nil || p.Readiness == nil {
				continue
			}
			for _, ep := range p.ExpectedPorts {
				gated[ep.Name] = true
			}
		}
	}
	if len(gated) > 0 {
		for _, command := range commands {
			if command == nil {
				continue
			}
			for _, p := range command.Procedures {
				if p != nil {
					for _, ep := range p.ExpectedPorts {
						if _, exists := gated[ep.Name]; !exists {
							gated[ep.Name] = false
						}
					}
				}
			}
		}
	}
	return gated
}
