package policy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// What srt's settings cannot say goes into its seatbelt profile: the module
// below patches it in memory, as node loads srt.

// denyJS is the module node imports before srt. A plain deny after srt's allow
// has no effect in seatbelt; one carrying a modifier (no-report) wins. srt is
// not started if its profile code no longer has the expected shape: the hook
// throws, and so does the spawn of a command that lacks the marker.
const denyJS = `import { registerHooks, syncBuiltinESMExports } from 'node:module';
import cp from 'node:child_process';
const { lines, anchor } = CONFIG;
const marker = 'foreman-deny-ports';
const fail = (m) => { throw new Error('foreman: ' + m + ' (D-650); sandbox not started'); };
let patched = false;
registerHooks({ load(url, context, next) {
  const r = next(url, context);
  if (!url.endsWith('/sandbox/macos-sandbox-utils.js')) return r;
  const parts = String(r.source).split(anchor);
  if (parts.length !== 2) fail('srt profile code changed');
  const add = " profile.push('; " + marker + "', ..." + JSON.stringify(lines) + ");";
  patched = true;
  return { ...r, source: parts[0] + anchor + add + parts[1] };
} });
const spawn = cp.spawn;
cp.spawn = function (command, ...rest) {
  const line = [command, ...(Array.isArray(rest[0]) ? rest[0] : [])].join(' ');
  if (!patched || !line.includes(marker)) fail('srt command carries no denies');
  return spawn.call(this, command, ...rest);
};
syncBuiltinESMExports();
`

const srtAnchor = `profile.push('(allow network-outbound (remote ip "localhost:*"))');`

// PortDenies are the profile lines that keep a sandbox off these loopback
// ports (D-650).
func PortDenies(ports []int) []string {
	out := []string{} // the module spreads it: null would stop srt
	for _, p := range ports {
		out = append(out, fmt.Sprintf(`(deny network-outbound (with no-report) (remote ip "localhost:%d"))`, p))
	}
	return out
}

// ProfileImport returns the node arguments that append lines to srt's profile.
func ProfileImport(lines []string) ([]string, error) {
	config, err := json.Marshal(map[string]any{"lines": lines, "anchor": srtAnchor})
	if err != nil {
		return nil, fmt.Errorf("sandbox: profile denies: %w", err)
	}
	src := strings.Replace(denyJS, "CONFIG", string(config), 1)
	// A data: URL, not a file: nothing a session could write runs unsandboxed.
	return []string{"--import", "data:text/javascript;base64," + base64.StdEncoding.EncodeToString([]byte(src))}, nil
}
