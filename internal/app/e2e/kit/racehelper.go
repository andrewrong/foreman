package kit

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// noExitSleep is the race runtime option that drops its 1s sleep at exit.
const noExitSleep = "atexit_sleep_ms=0"

// quietRaceHelper re-execs a helper process of the test binary (GOCACHEPROG,
// scripted child) without the race runtime's exit sleep. Every sandboxed go
// command and every session ends such a helper, so under -race the sleeps were
// most of the e2e packages' time. The runtime reads GORACE before main and the
// sandbox env allowlist drops it, so only a re-exec (same pid) can set it.
func quietRaceHelper() {
	env, ok := helperReexecEnv(os.Args, os.Environ())
	if !ok {
		return
	}
	exe, err := os.Executable()
	if err == nil {
		err = syscall.Exec(exe, os.Args, env)
	}
	fmt.Fprintln(os.Stderr, "kit: helper not re-execed:", err) // it runs on, only slower
}

// helperReexecEnv is the environment to re-exec with; false: run as is.
func helperReexecEnv(args, env []string) ([]string, bool) {
	helper := len(args) > 1 && args[1] == policy.FlagGoCacheProg || slices.Contains(env, scripted.EnvChild+"=1")
	if !helper {
		return nil, false
	}
	i := slices.IndexFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "GORACE=") })
	if i < 0 {
		return append(slices.Clone(env), "GORACE="+noExitSleep), true
	}
	if strings.Contains(env[i], "atexit_sleep_ms=") {
		return nil, false
	}
	out := slices.Clone(env)
	out[i] += " " + noExitSleep
	return out, true
}
