package routing

import (
	"cmp"
	"maps"
	"slices"

	"github.com/highcard-dev/daemon/internal/core/domain"
)

// TargetsFromPorts gives a shared port to the first procedure by command name
// and procedure order. Unclaimed ports are included with procedureIndex set to -1.
func TargetsFromPorts(commands map[string]*domain.CommandInstructionSet, ports []domain.Port, setEndpoint func(target *domain.RuntimeRoutingTarget, commandName string, procedureIndex int)) []domain.RuntimeRoutingTarget {
	gated := domain.ReadinessPorts(commands)
	portsByName := make(map[string]domain.Port, len(ports))
	for _, port := range ports {
		portsByName[port.Name] = port
	}
	targets := make([]domain.RuntimeRoutingTarget, 0, len(ports))
	claimed := make(map[string]bool, len(ports))
	for _, commandName := range slices.Sorted(maps.Keys(commands)) {
		command := commands[commandName]
		if command == nil {
			continue
		}
		for index, procedure := range command.Procedures {
			if procedure == nil {
				continue
			}
			for _, expected := range procedure.ExpectedPorts {
				if claimed[expected.Name] {
					continue
				}
				claimed[expected.Name] = true
				port := portsByName[expected.Name]
				target := domain.RuntimeRoutingTarget{
					Name: expected.Name, PortName: expected.Name, Port: port.Port, Protocol: port.Protocol,
					Procedure:      domain.ProcedureName(commandName, index, procedure),
					ReadinessGated: gated[expected.Name],
				}
				setEndpoint(&target, commandName, index)
				targets = append(targets, target)
			}
		}
	}
	for _, port := range ports {
		if claimed[port.Name] {
			continue
		}
		target := domain.RuntimeRoutingTarget{Name: port.Name, PortName: port.Name, Port: port.Port, Protocol: port.Protocol}
		setEndpoint(&target, "", -1)
		targets = append(targets, target)
	}
	slices.SortFunc(targets, func(a, b domain.RuntimeRoutingTarget) int { return cmp.Compare(a.Name, b.Name) })
	return targets
}
