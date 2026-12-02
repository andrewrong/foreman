package stages

import (
	"context"
	"os"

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
	bin := s.L0Bin
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		bin = exe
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
