package domain

import "testing"

func TestReadinessProbeValidation(t *testing.T) {
	p := &Procedure{Image: "backend", ExpectedPorts: []ExpectedPort{{Name: "web"}}}
	config := ReadinessProbe{Kind: "http", Port: "web", Path: "/health"}
	ports := []Port{{Name: "web", Port: 8080, Protocol: "http"}}
	c, err := config.Resolve(p, ports)
	if err != nil || c.PeriodSeconds != 5 || c.FailureThreshold != 3 || c.TimeoutSeconds != 2 || c.SuccessThreshold != 1 || c.Port != 8080 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	zero := int32(0)
	for _, invalid := range []ReadinessProbe{{Kind: "http", Port: "web", Path: "//remote/a"}, {Kind: "http", Port: "web", Path: "https://upstream"}, {Kind: "tcp", Port: "web", Path: "/health"}, {Kind: "tcp", Port: "unknown"}, {Kind: "tcp", Port: "web", TimeoutSeconds: &zero}, {Kind: "tcp", Port: "web", InitialDelaySeconds: -1}, {Kind: "dns", Port: "web"}} {
		if _, err := invalid.Resolve(p, ports); err == nil {
			t.Fatalf("accepted invalid probe %+v", invalid)
		}
	}
	ports[0].Protocol = "udp"
	if _, err := config.Resolve(p, ports); err == nil {
		t.Fatal("accepted UDP serving port")
	}
}

func TestGatedPortOwnership(t *testing.T) {
	ports := []ExpectedPort{{Name: "web"}}
	serving := &Procedure{ExpectedPorts: ports, Readiness: &ReadinessProbe{Kind: "tcp", Port: "web"}}
	gated := map[string]bool{"web": true}
	job := &Procedure{ExpectedPorts: ports, Command: []string{"sh", "-c", "echo druid-coldstarter"}}
	wake := &Procedure{ExpectedPorts: ports, Command: []string{"/bin/druid-coldstarter"}}
	if len(job.RoutablePorts(gated, true)) > 0 || len(wake.RoutablePorts(gated, false)) > 0 {
		t.Fatal("unprobed producer claimed a gated port")
	}
	if len(wake.RoutablePorts(gated, true)) != 1 || len(serving.RoutablePorts(gated, false)) != 1 {
		t.Fatal("serving or wake procedure lost the gated port")
	}
	cmd := &CommandInstructionSet{Procedures: []*Procedure{wake, serving}, Run: RunModePersistent}
	if err := validateReadinessWake(cmd, serving); err == nil {
		t.Fatal("built-in wake cannot receive traffic as an init container on the gated port")
	}
	cmd.Procedures[0] = job
	if err := validateReadinessWake(cmd, serving); err != nil {
		t.Fatal(err)
	}
}
