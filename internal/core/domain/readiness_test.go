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
