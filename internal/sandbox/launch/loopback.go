package launch

// D-650: access.local_bind makes srt allow every outbound connection to
// localhost, so a session could reach the live services of this machine. srt
// has no setting for it; its profile is patched in memory, as node loads it,
// with a deny per port that is in use or belongs to a live service
// (policy.ProfileImport).

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// denyLivePorts returns the node arguments that keep a local_bind sandbox off
// live ports, nil when pol allows no local connections anyway. Linux srt gives
// the sandbox its own network namespace. It fails closed.
func (l Launcher) denyLivePorts(ctx context.Context, pol policy.Policy) ([]string, error) {
	if l.SrtPath == "" || !pol.LocalBind() || runtime.GOOS != "darwin" {
		return nil, nil
	}
	if l.NodeDir == "" {
		return nil, errors.New("launch: access.local_bind needs sandbox.node_dir to keep the sandbox off live ports (D-650)")
	}
	ports, err := l.livePorts(ctx)
	if err != nil {
		return nil, err
	}
	return policy.ProfileImport(policy.PortDenies(ports))
}

// livePorts are the ports listening now and the ones of configured services.
func (l Launcher) livePorts(ctx context.Context) ([]int, error) {
	list := l.Listening
	if list == nil {
		list = netstatListening
	}
	ports, err := list(ctx)
	if err == nil && l.KnownPorts != nil {
		var known []int
		known, err = l.KnownPorts()
		ports = append(ports, known...)
	}
	if err != nil {
		return nil, fmt.Errorf("launch: live ports to deny: %w (D-650)", err)
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

// netstatListening asks netstat, which sees the sockets of every user (lsof,
// and so gopsutil on darwin, only this user's).
func netstatListening(ctx context.Context) ([]int, error) {
	out, err := exec.CommandContext(ctx, "/usr/sbin/netstat", "-an", "-p", "tcp").Output()
	if err != nil {
		return nil, fmt.Errorf("netstat: %w", err)
	}
	return parseListening(string(out))
}

// parseListening returns the local ports of the LISTEN rows of netstat -an.
// Output without the header or without any listener is not believed.
func parseListening(out string) ([]int, error) {
	var ports []int
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || !strings.HasPrefix(f[0], "tcp") || f[len(f)-1] != "LISTEN" {
			continue
		}
		p, err := strconv.Atoi(f[3][strings.LastIndex(f[3], ".")+1:])
		if err != nil {
			return nil, fmt.Errorf("netstat: unreadable listener %q", line)
		}
		ports = append(ports, p)
	}
	if !strings.Contains(out, "Local Address") || len(ports) == 0 {
		return nil, errors.New("netstat: unexpected output, no listeners")
	}
	return ports, nil
}
