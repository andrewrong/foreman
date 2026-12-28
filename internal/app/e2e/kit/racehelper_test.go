package kit

import (
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// Under -race a process sleeps 1s at exit unless GORACE says otherwise, and the
// sandbox env allowlist drops GORACE, so a helper re-execs itself with it.
func TestHelperReexecEnv(t *testing.T) {
	child := []string{scripted.EnvChild + "=1"}
	prog := []string{"e2e.test", policy.FlagGoCacheProg}
	for _, c := range []struct {
		name      string
		args, env []string
		want      []string // nil: run as is
	}{
		{"gocacheprog", prog, []string{"A=1"}, []string{"A=1", "GORACE=atexit_sleep_ms=0"}},
		{"scripted child", []string{"e2e.test"}, child, append(slices.Clone(child), "GORACE=atexit_sleep_ms=0")},
		{"keeps other race options", prog, []string{"GORACE=halt_on_error=1"}, []string{"GORACE=halt_on_error=1 atexit_sleep_ms=0"}},
		{"already re-execed", prog, []string{"GORACE=atexit_sleep_ms=0"}, nil},
		{"the test process itself", []string{"e2e.test", "-test.v"}, []string{"A=1"}, nil},
	} {
		got, ok := helperReexecEnv(c.args, c.env)
		if ok != (c.want != nil) || (ok && !slices.Equal(got, c.want)) {
			t.Errorf("%s: env %q reexec %v, want %q", c.name, got, ok, c.want)
		}
	}
}
