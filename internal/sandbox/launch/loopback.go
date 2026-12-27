package launch

// D-650: access.local_bind makes srt allow every outbound connection to
// localhost, so a session could reach the live services of this machine. srt
// has no setting for it; its profile is patched in memory, as node loads it,
// with a deny per port that is in use or belongs to a live service.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// denyJS is the module node imports before srt. A plain deny after srt's allow
// has no effect in seatbelt; one carrying a modifier (no-report) wins. srt is
// not started if its profile code no longer has the expected shape: the hook
// throws, and so does the spawn of a command that lacks the marker.
const denyJS = `import { registerHooks, syncBuiltinESMExports } from 'node:module';
import cp from 'node:child_process';
const { ports, anchor } = CONFIG;
const marker = 'foreman-deny-ports';
const fail = (m) => { throw new Error('foreman: ' + m + ' (D-650); sandbox not started'); };
let patched = false;
registerHooks({ load(url, context, next) {
  const r = next(url, context);
  if (!url.endsWith('/sandbox/macos-sandbox-utils.js')) return r;
  const parts = String(r.source).split(anchor);
  if (parts.length !== 2) fail('srt profile code changed');
  const add = " profile.push('; " + marker + "'); for (const p of " + JSON.stringify(ports) +
    ") profile.push('(deny network-outbound (with no-report) (remote ip \"localhost:' + p + '\"))');";
  patched = true;
  return { ...r, source: parts[0] + anchor + add + parts[1] };
} });
const spawn = cp.spawn;
cp.spawn = function (command, ...rest) {
  const line = [command, ...(Array.isArray(rest[0]) ? rest[0] : [])].join(' ');
  if (!patched || !line.includes(marker)) fail('srt command carries no port denies');
  return spawn.call(this, command, ...rest);
};
syncBuiltinESMExports();
`

const srtAnchor = `profile.push('(allow network-outbound (remote ip "localhost:*"))');`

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
	config, err := json.Marshal(map[string]any{"ports": slices.Compact(ports), "anchor": srtAnchor})
	if err != nil {
		return nil, fmt.Errorf("launch: port denies: %w", err)
	}
	src := strings.Replace(denyJS, "CONFIG", string(config), 1)
	// A data: URL, not a file: nothing a session could write runs unsandboxed.
	return []string{"--import", "data:text/javascript;base64," + base64.StdEncoding.EncodeToString([]byte(src))}, nil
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
