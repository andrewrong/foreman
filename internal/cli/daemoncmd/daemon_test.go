package daemoncmd_test

import (
	"bytes"
	"testing"

	"github.com/andrewrong/foreman/internal/cli/daemoncmd"
)

const daemonUsage = "usage: foreman daemon [--tick <duration>] [--lock-wait <duration>]\n"

func TestRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
	}{
		{"daemon extra arg", []string{"x"}},
		{"daemon zero tick", []string{"--tick", "0s"}},
		{"daemon negative lock wait", []string{"--lock-wait", "-1s"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out, errb bytes.Buffer
			if code := daemoncmd.Run(tt.args, &out, &errb); code != 2 {
				t.Errorf("code = %d, want 2", code)
			}
			if out.String() != "" {
				t.Errorf("stdout = %q, want empty", out.String())
			}
			if errb.String() != daemonUsage {
				t.Errorf("stderr = %q, want %q", errb.String(), daemonUsage)
			}
		})
	}
}
