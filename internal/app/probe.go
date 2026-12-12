package app

import (
	"context"
	"fmt"
	"sync"

	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// probeRunID is the Run id of every program probe (short, like healthRunID).
const probeRunID = "pp"

// probeLang names the run directory of the program probe under
// <home>/health/<project>, apart from the health check's own.
const probeLang = "probe"

// newProgramProbe builds the program probe of a project (D-309): programs are
// resolved with `command -v` in the check stage's sandbox, environment and PATH
// on a clean checkout of the default branch head of the project's main
// workspace, the same place its acceptance items run. Probes of a project run
// one at a time.
func newProgramProbe(home, project string, p *Project, c stages.Check, grants *policy.ToolGrants) func(context.Context, []string) ([]string, error) {
	var mu sync.Mutex
	return func(ctx context.Context, programs []string) ([]string, error) {
		mu.Lock()
		defer mu.Unlock()
		grants.AddPrograms(ctx, project, "acceptance verify", programs) // D-383: granted before the first run
		def, err := p.Mirror.TargetBranch(ctx)
		if err != nil {
			return nil, fmt.Errorf("default branch: %w", err)
		}
		sha, err := p.Mirror.BranchSHA(ctx, def)
		if err != nil {
			return nil, fmt.Errorf("default branch head: %w", err)
		}
		if err := p.Integ.SyncFromMirror(ctx); err != nil {
			return nil, fmt.Errorf("sync integration dir: %w", err)
		}
		dir, err := stagecheck.HealthRunDir(home, project, probeLang)
		if err != nil {
			return nil, err
		}
		return stagecheck.ProbePrograms(ctx, c.Env(), stagecheck.HealthRequest{RunID: probeRunID, Head: sha, RunDir: dir}, programs)
	}
}
