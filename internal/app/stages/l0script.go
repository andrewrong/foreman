package stages

import (
	"context"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// L0CheckEnv names the variable holding the path of the advisory L0 script of a
// coder session (D-221); L0CheckScript is its name in the run directory.
const (
	L0CheckEnv    = "FOREMAN_L0_CHECK"
	L0CheckScript = stagecheck.L0ScriptFile
)

// withL0Script writes the run's advisory L0 script and adds its path to the
// invocation environment. It is best effort: the check stage stays the
// authority (D-221), so a script that cannot be made only means the coder has
// no variable, never a failed launch.
func (s Session) withL0Script(ctx context.Context, job sched.SessionJob, inv *api.Invocation) {
	if s.L0 == nil || job.Role != sched.RoleCoder || job.SessionRepo == "" {
		return
	}
	req := *s.L0
	req.Repo, req.BaseRef, req.RunDir = job.SessionRepo, integrate.DefaultRef, job.RunDir
	if f := job.Brief.LastFailure; f != nil {
		req.Forced = f.FailingTests // D-732
	}
	bin := s.l0Bin()
	if bin == "" {
		return
	}
	path, err := stagecheck.WriteScript(req, bin)
	if err != nil {
		return
	}
	env := map[string]string{L0CheckEnv: path}
	for k, v := range inv.Env {
		env[k] = v
	}
	inv.Env = env
}

// l0Bin is the foreman binary the L0 script calls back into, symlinks resolved:
// the release directory it lives in, not the "current" link, so a deploy while
// the session runs cannot swap it (D-222 ⑥). Empty when it cannot be found.
func (s Session) l0Bin() string {
	bin := s.L0Bin
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return ""
		}
		bin = exe
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	return bin
}

// l0ReadPaths is the directory of the foreman binary, read-only inside a coder
// session's sandbox: the L0 script has to run it, and the data volume that
// holds the releases is a deny root (D-080). Not copied into the writable run
// directory.
func (s Session) l0ReadPaths(job sched.SessionJob) []string {
	if s.L0 == nil || job.Role != sched.RoleCoder || job.SessionRepo == "" {
		return nil
	}
	if bin := s.l0Bin(); bin != "" {
		return []string{filepath.Dir(bin)}
	}
	return nil
}
