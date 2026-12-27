package services

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// LoopbackPorts is LoopbackPortsOf home's services.toml.
func LoopbackPorts(home string, addrs []string) ([]int, error) {
	all, err := Load(home, filepath.Join(home, "config", "services.toml"))
	if err != nil {
		return nil, err
	}
	return LoopbackPortsOf(all, addrs)
}

// LoopbackPortsOf returns the TCP ports of the live services of this machine:
// the health and tailnet ports of all, and the ports of addrs (host:port or
// http URL). No sandbox may connect to them (D-650). A service with neither
// (a worker) has no port; a port that cannot be resolved is an error, which
// also refuses every local_bind sandbox, so `config check` calls this too.
func LoopbackPortsOf(all map[string]*Service, addrs []string) ([]int, error) {
	var ports []int
	var errs []error
	for _, n := range slices.Sorted(maps.Keys(all)) {
		s := all[n]
		if s.Health != "" {
			p, err := portOf(s.Health)
			if err != nil {
				errs = append(errs, fmt.Errorf("service %s: health: %w", n, err))
			}
			ports = append(ports, p)
		}
		if s.Tailnet.Port != 0 {
			ports = append(ports, s.Tailnet.Port)
		}
	}
	for _, a := range addrs {
		p, err := portOf(a)
		if err != nil {
			errs = append(errs, err)
		}
		ports = append(ports, p)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return ports, nil
}

func portOf(addr string) (int, error) {
	var port string
	var err error
	if strings.Contains(addr, "://") {
		var u *url.URL
		if u, err = url.Parse(addr); err == nil {
			if port = u.Port(); port == "" {
				port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
			}
		}
	} else {
		_, port, err = net.SplitHostPort(addr)
	}
	n, aerr := strconv.Atoi(port)
	if err != nil || aerr != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("no port in live service address %q", addr)
	}
	return n, nil
}
