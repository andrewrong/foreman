package policy

import (
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/shirou/gopsutil/v4/load"
)

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reserved names the caller may not use for a credential.
// pnpmVerifyDepsEnv is pnpm 12's spelling of verify-deps-before-run (it ignores
// npm_config_ for it; pnpm 10 defaults to off).
const pnpmVerifyDepsEnv = "pnpm_config_verify_deps_before_run"

// jsWorkersEnv is the variable vitest 5 reads after resolving the project's
// config to cap its worker pool (D-607); jest has no env equivalent (--maxWorkers only).
const jsWorkersEnv = "VITEST_MAX_WORKERS"

// cpuShareEnv is the tool-neutral name of the same share, for test scripts of
// runners with no variable of their own, e.g. node --test (D-730).
const cpuShareEnv = "FOREMAN_CPU_SHARE"

func reserved() map[string]bool {
	return map[string]bool{
		"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "TERM": true,
		"GOCACHE": true, "GOMODCACHE": true, "GOCACHEPROG": true, EnvGoCacheBase: true, "GOFLAGS": true, "GOPROXY": true, "GOTOOLCHAIN": true, "GOMAXPROCS": true, jsWorkersEnv: true, cpuShareEnv: true,
		"CLAUDE_TMPDIR": true, "XDG_RUNTIME_DIR": true, pnpmVerifyDepsEnv: true, "CLAUDE_CODE_TMPDIR": true, "GOTMPDIR": true, "TMPPREFIX": true,
		"GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_NOSYSTEM": true, "UV_LINK_MODE": true, "SDKROOT": true,
		"MISE_OFFLINE": true, "MISE_AUTO_INSTALL": true, "MISE_EXEC_AUTO_INSTALL": true, "MISE_NOT_FOUND_AUTO_INSTALL": true, "MISE_TRUSTED_CONFIG_PATHS": true, "MISE_DATA_DIR": true,
	}
}

func checkCreds(in Inputs) error {
	seen := map[string]bool{}
	add := func(kind, name, value string) error {
		_, cache := in.LangCaches[name]
		if !envNameRE.MatchString(name) || reserved()[name] || cache {
			return fmt.Errorf("policy: invalid %s name %q", kind, name)
		}
		if seen[name] {
			return fmt.Errorf("policy: duplicate credential %q", name)
		}
		if value == "" || strings.ContainsRune(value, 0) {
			return fmt.Errorf("policy: invalid value for %s %q", kind, name)
		}
		seen[name] = true
		return nil
	}
	if in.Model != nil {
		if err := add("model token", in.Model.Name, in.Model.Value); err != nil {
			return err
		}
	}
	for _, c := range in.TestCreds {
		if err := add("test credential", c.Name, c.Value); err != nil {
			return err
		}
	}
	return nil
}

// AllowedNames returns the sorted names of every variable Env can emit
// (fixed allowlist plus the supplied credentials).
func (p Policy) AllowedNames() []string {
	set := map[string]bool{}
	for _, kv := range p.Env() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			set[kv[:i]] = true
		}
	}
	return sortedKeys(set)
}

// SessionEnv marks a process as part of a pipeline session (or its L0 check),
// so that foreman commands that sessions may not use can say so (D-648).
const SessionEnv = "FOREMAN_PIPELINE_SESSION"

// Env builds the session environment from scratch: an explicit allowlist plus
// the C-08 credentials given to New. It never consults os.Environ.
func (p Policy) Env() []string {
	in := p.in
	lang := in.Lang
	if lang == "" {
		lang = "en_US.UTF-8"
	}
	tmp := p.Tmp() // D-102: the short directory, so project tests can bind unix sockets
	m := map[string]string{
		"PATH":          in.fullPath(),
		"HOME":          p.Home(),
		"TMPDIR":        tmp,
		"CLAUDE_TMPDIR": tmp,
		// Go compile intermediates and test binaries follow the run dir (D-499).
		"GOTMPDIR": tmp,
		// Claude Code 2.1.332 reads CLAUDE_CODE_TMPDIR for its per-session temp
		// dir; without it the Bash tool fails in srt (EPERM under the system temp dir).
		"CLAUDE_CODE_TMPDIR": tmp,
		"TMPPREFIX":          tmp + "/zsh",
		// D-545: pnpm 12 takes its store operation lock under XDG_RUNTIME_DIR,
		// else in a fixed system temp path the sandbox denies.
		"XDG_RUNTIME_DIR": tmp,
		// D-562: pnpm 12 installs by itself before exec/run when node_modules looks
		// out of sync (a linked warm tree always does); the sandbox refuses that
		// install and the real diagnostics drown in its EPERM. The prepare step's
		// own `pnpm install --frozen-lockfile` still stops a lockfile mismatch.
		pnpmVerifyDepsEnv: "false",
		"LANG":            lang,
		"TERM":            "dumb",
		"GOCACHE":         p.GoCache(),
		"GOMODCACHE":      p.GoModCache(),
		// Task 375: the toolchain mise resolved is the one. Without this go reads
		// a newer go/toolchain line of go.mod and tries to download that toolchain
		// into the read-only module cache ("operation not permitted").
		"GOTOOLCHAIN": "local",
		SessionEnv:    "1",
		// D-082: git reads no owner or system config, only the generated file.
		"GIT_CONFIG_GLOBAL":   p.GitConfigPath(),
		"GIT_CONFIG_NOSYSTEM": "1",
	}
	if prog := p.GoCacheProg(); prog != "" && quotable(in.warm.ProgExe) {
		m["GOCACHEPROG"] = prog // D-178: private overlay over the read-only warm base
		m[EnvGoCacheBase] = p.GoCacheBase()
	}
	if d := p.sharedDir("gomodcache"); d != "" && !strings.ContainsAny(d, " ,\t\"'\\") {
		// D-178: the shared module cache is read-only. A session that must add a
		// module sets GOMODCACHE to a private directory; the shared downloads
		// stay reachable as a file proxy ahead of the registries (a miss falls through).
		m["GOPROXY"] = "file://" + d + "/cache/download,https://proxy.golang.org,direct"
	}
	for v, name := range in.LangCaches {
		m[v] = p.LangCache(name)
	}
	for k, v := range in.miseEnv() {
		m[k] = v
	}
	for k, v := range in.ToolEnv {
		if _, set := m[k]; !set && envNameRE.MatchString(k) && !reserved()[k] && v != "" {
			m[k] = v
		}
	}
	if in.SDKRoot != "" && !strings.ContainsRune(in.SDKRoot, 0) {
		m["SDKROOT"] = in.SDKRoot // D-366: the bare Command Line Tools cc needs it for C headers
	}
	if in.GoFlags != "" {
		m["GOFLAGS"] = in.GoFlags
	}
	if n := in.procShare(); n > 0 {
		m["GOMAXPROCS"] = strconv.Itoa(n)
		m[jsWorkersEnv] = strconv.Itoa(n) // D-607: JS test runners spawn one worker per core unless capped
		m[cpuShareEnv] = strconv.Itoa(n)
		p.capTests(m, n)
	}
	if in.Model != nil {
		m[in.Model.Name] = in.Model.Value
	}
	for _, c := range in.TestCreds {
		m[c.Name] = c.Value
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

// capTests caps what GOMAXPROCS does not reach (D-735): cargo's build jobs and
// test threads, pytest-xdist's "auto" and, through a preloaded file, node's
// test runner. A lower value the tool environment set stays.
func (p Policy) capTests(m map[string]string, share int) {
	for _, name := range []string{"CARGO_BUILD_JOBS", "RUST_TEST_THREADS", "NEXTEST_TEST_THREADS", "PYTEST_XDIST_AUTO_NUM_WORKERS"} {
		if v, err := strconv.Atoi(m[name]); err != nil || v < 1 || v > share {
			m[name] = strconv.Itoa(share)
		}
	}
	require := `--require "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p.NodeCapPath()) + `"`
	m["NODE_OPTIONS"] = strings.TrimSpace(m["NODE_OPTIONS"] + " " + require)
}

// NodeCapPath is where the launcher writes suite.NodeCap, in the run HOME.
func (p Policy) NodeCapPath() string { return filepath.Join(p.Home(), ".node-cap.cjs") }

// procShare is the CPU share for one launch (D-614): the configured GoMaxProcs
// is the ceiling; with a Machine reader the share shrinks to the cores the
// load average leaves free, never below 1. 0 means no budget configured.
func (in Inputs) procShare() int {
	if in.GoMaxProcs <= 0 || in.Machine == nil {
		return max(in.GoMaxProcs, 0)
	}
	ncpu, load1 := in.Machine()
	free := int(math.Floor(float64(ncpu) - load1))
	return max(1, min(in.GoMaxProcs, free))
}

// SystemMachine reads the real logical CPU count and 1-minute load average;
// a failed read reports no load.
func SystemMachine() (int, float64) {
	var l1 float64
	if a, err := load.Avg(); err == nil {
		l1 = a.Load1
	}
	return runtime.NumCPU(), l1
}
