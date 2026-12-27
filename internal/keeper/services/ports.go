package services

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// LoopbackPorts returns the TCP ports of the live services of this machine:
// the health and tailnet ports of home's services.toml, and the ports of
// addrs (host:port or http URL). No sandbox may connect to them (D-650).
func LoopbackPorts(home string, addrs []string) ([]int, error) {
	all, err := Load(home, filepath.Join(home, "config", "services.toml"))
	if err != nil {
		return nil, err
	}
	var ports []int
	for _, s := range all {
		if s.Health != "" {
			addrs = append(addrs[:len(addrs):len(addrs)], s.Health)
		}
		if s.Tailnet.Port != 0 {
			ports = append(ports, s.Tailnet.Port)
		}
	}
	for _, a := range addrs {
		p, err := portOf(a)
		if err != nil {
			return nil, err
		}
		ports = append(ports, p)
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
	if err != nil || aerr != nil {
		return 0, fmt.Errorf("no port in live service address %q", addr)
	}
	return n, nil
}
