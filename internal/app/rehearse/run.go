package rehearse

import (
	"context"

	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// FromProject sets what the rehearsal takes from the project's configuration.
func (in *Inputs) FromProject(p schema.Project) {
	in.ConfigHash, in.L0, in.Approved = ConfigHash(p), L0Lines(p.L0, p.CI), stages.ApprovedImages(p)
}

// Inputs is everything one rehearsal needs; the caller (internal/app) fills it
// from the live project, this package never reads live state itself.
type Inputs struct {
	Project string
	// Sources are local git directories holding Branch, tried in order (the
	// project's mirror, then its working copy); Branch is the base branch.
	Sources []string
	Branch  string
	Terms   []string
	// Approved are the project's approved images (D-636).
	Approved []privguard.ApprovedImage
	// BaseSHA and ConfigHash identify what was rehearsed; the caller records
	// them with the result (D-425).
	BaseSHA, ConfigHash string
	// Acc is the tool environment shared with draft check; nil fields take the
	// real implementation. Override are the project's profile overrides.
	Acc      Acc
	Override map[string]model.ProfileOverride
	// Prepare is the optional extra check of stage 1 (the onboarding check
	// the pipeline uses), run besides the install steps.
	Prepare func(ctx context.Context) Step
	// L0 are the shell lines of stage 2: the L0 commands and [[ci]] l0 rows.
	L0 []string
	// SandboxL0, when set, replaces L0 for stage 2: it runs the project's L0
	// in the project's sandbox and access settings, like the pre-dispatch
	// self-check (D-464). L0 stays the fallback of callers without a sandbox.
	SandboxL0 func(ctx context.Context) (stagecheck.Health, error)
	// Services are the keeper services of this project; All are all declared
	// services (for the unique-port check).
	Services []*services.Service
	All      map[string]*services.Service
	// CIState reads the CI state of the base head; CIFindings are the OB-20
	// findings of the workflow files.
	CIState    func(ctx context.Context) (string, error)
	CIFindings []string
}

// Run runs every stage in a scratch checkout and removes it. It only reads
// Sources; nothing outside the scratch directory is written. Stage 1 runs the
// install steps of the acceptance stage (stage/check PrepareSteps), the same
// path `foreman draft check` takes.
func Run(ctx context.Context, in Inputs) Report {
	r := Report{Project: in.Project}
	add := func(s ...Step) { r.Steps = append(r.Steps, s...) }
	acc := in.Acc.Filled()
	dir, cleanup, err := acc.Checkout(ctx, in.Sources, in.Branch)
	if err != nil {
		add(Step{Stage: StagePrepare, Name: "干净检出基线分支", Detail: err.Error(), Class: ClassForeman})
		return r
	}
	defer cleanup()
	add(prepareStage(ctx, acc, dir, in))
	if in.Prepare != nil {
		add(in.Prepare(ctx))
	}
	if in.SandboxL0 != nil {
		add(SandboxDryRun(ctx, in.SandboxL0))
	} else {
		add(DryRun(ctx, acc, dir, in.L0))
	}
	add(StrictTree(ctx, dir, in.Terms, in.Approved...))
	var state string
	var serr error
	if in.CIState != nil {
		state, serr = in.CIState(ctx)
	}
	add(CIStage(state, serr, in.CIFindings))
	for _, s := range in.Services {
		add(ScratchBuild(ctx, acc, in.Sources, in.Branch, s))
		add(StaticChecks(dir, s, in.All)...)
	}
	return r
}

// prepareStage is stage 1: the environment is prepared the way the pipeline
// prepares it before acceptance. A failing install step is the project's
// (lockfile or manifest), a broken tool environment is foreman's.
func prepareStage(ctx context.Context, acc Acc, dir string, in Inputs) Step {
	st := Step{Stage: StagePrepare, Name: "环境准备（安装依赖）", Class: ClassProject}
	env, prefix, _, err := acc.Tools(dir)
	if err != nil {
		st.Detail, st.Class = err.Error(), ClassForeman
		return st
	}
	if why := acc.Prepare(ctx, dir, env, prefix, in.Override); why != "" {
		st.Detail = why
		return st
	}
	st.OK = true
	return st
}
