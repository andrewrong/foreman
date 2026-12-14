package rehearse

import (
	"context"
	"os"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// Inputs is everything one rehearsal needs; the caller (internal/app) fills it
// from the live project, this package never reads live state itself.
type Inputs struct {
	Project string
	// Repo is a local git directory holding Branch (the project's mirror).
	Repo, Branch string
	Terms        []string
	// Prepare is stage 1: environment preparation and the base L0, taken from
	// the same onboarding check the pipeline uses.
	Prepare func(ctx context.Context) Step
	// L0 are the shell lines of stage 2: the L0 commands and [[ci]] l0 rows.
	L0 []string
	// Services are the keeper services of this project; All are all declared
	// services (for the unique-port check).
	Services []*services.Service
	All      map[string]*services.Service
	// CIState reads the CI state of the base head; CIFindings are the OB-20
	// findings of the workflow files.
	CIState    func(ctx context.Context) (string, error)
	CIFindings []string
	Environ    []string
}

// Run runs every stage in a scratch checkout and removes it. It only reads
// Repo; nothing outside the scratch directory is written.
func Run(ctx context.Context, in Inputs) Report {
	r := Report{Project: in.Project}
	add := func(s ...Step) { r.Steps = append(r.Steps, s...) }
	if in.Prepare != nil {
		add(in.Prepare(ctx))
	}
	dir, err := os.MkdirTemp("", "rehearse-")
	if err != nil {
		add(Step{Stage: StageDryRun, Name: "临时目录", Detail: err.Error(), Class: ClassForeman})
		return r
	}
	defer os.RemoveAll(dir)
	if err := Checkout(ctx, in.Repo, in.Branch, dir); err != nil {
		add(Step{Stage: StageDryRun, Name: "干净检出基线分支", Detail: err.Error(), Class: ClassForeman})
		return r
	}
	add(DryRun(ctx, dir, in.L0, in.Environ), StrictTree(ctx, dir, in.Terms))
	var state string
	var serr error
	if in.CIState != nil {
		state, serr = in.CIState(ctx)
	}
	add(CIStage(state, serr, in.CIFindings))
	for _, s := range in.Services {
		add(ScratchBuild(ctx, in.Repo, in.Branch, s, in.Environ))
		add(StaticChecks(dir, s, in.All)...)
	}
	return r
}
