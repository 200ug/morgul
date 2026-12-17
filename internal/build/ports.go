package build

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"200ug/morgul/internal/config"
)

const (
	maxPort        = 65535
	maxPortRetries = 3
)

type portProbe func(port int) (bool, error)

// Returns the next free host port for each mapping, keeping container ports
// fixed. A requested host port that is free is reserved for its own mapping so
// earlier mappings cannot take it.
func resolvePorts(ports []config.PortMap, probe portProbe) ([]config.PortMap, error) {
	if len(ports) == 0 {
		return ports, nil
	}

	availability := map[int]bool{}
	check := func(port int) (bool, error) {
		if ok, seen := availability[port]; seen {
			return ok, nil
		}
		ok, err := probe(port)
		if err != nil {
			return false, fmt.Errorf("checking host port %d: %w", port, err)
		}
		availability[port] = ok
		return ok, nil
	}

	reserved := map[int]int{}
	requested := map[int]bool{}
	for i, p := range ports {
		if p.Host < 1 || p.Host > maxPort {
			return nil, fmt.Errorf("invalid host port %d", p.Host)
		}
		if requested[p.Host] {
			continue
		}
		requested[p.Host] = true
		ok, err := check(p.Host)
		if err != nil {
			return nil, err
		}
		if ok {
			reserved[p.Host] = i
		}
	}

	resolved := make([]config.PortMap, len(ports))
	assigned := map[int]bool{}
	for i, p := range ports {
		port := p.Host
		for port <= maxPort {
			if owner, ok := reserved[port]; ok && owner != i {
				port++
				continue
			}
			if assigned[port] {
				port++
				continue
			}
			ok, err := check(port)
			if err != nil {
				return nil, err
			}
			if ok {
				assigned[port] = true
				resolved[i] = config.PortMap{Host: port, Container: p.Container}
				break
			}
			port++
		}
		if port > maxPort {
			return nil, fmt.Errorf("no available host port for container port %d starting at %d", p.Container, p.Host)
		}
	}
	return resolved, nil
}

func probeHostPort(port int) (bool, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err == nil {
		ln.Close()
		return true, nil
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return false, nil
	}
	return false, err
}

func allPortsAvailable(ports []config.PortMap, probe portProbe) (bool, error) {
	for _, p := range ports {
		ok, err := probe(p.Host)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func portRemapWarnings(requested, resolved []config.PortMap) []string {
	var warnings []string
	for i := range requested {
		if requested[i].Host != resolved[i].Host {
			warnings = append(warnings, fmt.Sprintf("port %d:%d remapped to %d:%d",
				requested[i].Host, requested[i].Container, resolved[i].Host, resolved[i].Container))
		}
	}
	return warnings
}
