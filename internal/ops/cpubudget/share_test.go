package cpubudget

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// test:cpu-command-exports-share (D-730): `foreman cpu -- <cmd>` gives the
// command FOREMAN_CPU_SHARE, never above the GOMAXPROCS it runs with, and keeps
// a share an outer foreman layer already set.
func TestCpuCommandExportsShare(t *testing.T) {
	for _, c := range []struct {
		name, outerShare, outerProcs, want string
	}{
		{"own budget", "", "", "2 2"}, // a light run
		{"outer share kept", "1", "", "1 2"},
		{"outer procs cap the share", "", "1", "1 1"},
		{"higher outer procs do not raise it", "", "9", "2 9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("FOREMAN_CPU_DIR", t.TempDir())
			for name, v := range map[string]string{"FOREMAN_CPU_SHARE": c.outerShare, "GOMAXPROCS": c.outerProcs} {
				t.Setenv(name, v)
				if v == "" {
					os.Unsetenv(name) // restored by the Setenv cleanup
				}
			}
			var o, er bytes.Buffer
			if code := Main([]string{"--weight", "light", "--", "sh", "-c", "echo $FOREMAN_CPU_SHARE $GOMAXPROCS"}, &o, &er); code != 0 {
				t.Fatalf("exit %d\n%s", code, er.String())
			}
			if got := strings.TrimSpace(o.String()); got != c.want {
				t.Errorf("FOREMAN_CPU_SHARE GOMAXPROCS = %q, want %q", got, c.want)
			}
		})
	}
}
