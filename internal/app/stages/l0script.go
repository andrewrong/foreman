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
	L0CheckScript = "l0-check.sh"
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
	req.Repo, req.BaseRef = job.SessionRepo, integrate.DefaultRef
	script, _, err := stagecheck.L0Script(ctx, req)
	if err != nil {
		return
	}
	path := filepath.Join(job.RunDir, L0CheckScript)
	if os.WriteFile(path, script, 0o700) != nil {
		return
	}
	env := map[string]string{L0CheckEnv: path}
	for k, v := range inv.Env {
		env[k] = v
	}
	inv.Env = env
}
