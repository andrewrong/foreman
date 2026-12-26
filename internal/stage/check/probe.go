package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// probeScript prints one "[missing] <program>" line per argument that
// `command -v` cannot resolve, and always exits 0.
const probeScript = `for p in "$@"; do command -v "$p" >/dev/null 2>&1 || echo "[missing] $p"; done`

// ProbePrograms resolves programs with `command -v` the way an acceptance item
// would find them (D-309): the same sandbox, environment and PATH as
// runAcceptance, on a clean checkout of r.Head. It returns the programs that do
// not resolve, in the order given. An error means the probe could not be run
// and says nothing about the programs.
func ProbePrograms(ctx context.Context, env Env, r HealthRequest, programs []string) ([]string, error) {
	if len(programs) == 0 {
		return nil, nil
	}
	env = env.withScanner()
	defer launch.HoldTmp(r.RunDir)()
	var log string
	argv := append([]string{"sh", "-c", probeScript, "probe"}, programs...)
	ev, err := runL0(ctx, env, l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: r.Head, Base: r.Head,
		Commands: [][]string{argv}, All: true, Persistent: true, Nice: false, Log: &log})
	_ = os.RemoveAll(filepath.Join(r.RunDir, "l0"))
	if err != nil {
		return nil, err
	}
	if ev.Name != model.EventCheckPass {
		return nil, &probeError{detail: ev.Detail + " " + ev.LogTail}
	}
	gone := map[string]bool{}
	for _, l := range strings.Split(log, "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(l), "[missing] "); ok {
			gone[p] = true
		}
	}
	var out []string
	for _, p := range programs {
		if gone[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

type probeError struct{ detail string }

func (e *probeError) Error() string {
	return "the program probe did not run: " + strings.TrimSpace(e.detail)
}
