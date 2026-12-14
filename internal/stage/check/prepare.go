package check

import (
	"bytes"
	"context"
	"slices"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// PrepareStep is one prepare command of the L0 plan (the profile's install of
// a language root): Argv runs in Dir, relative to the checkout.
type PrepareStep struct {
	Argv []string
	Dir  string
}

// PrepareSteps are the prepare commands the acceptance stage runs before an
// acceptance command on the checkout repo (D-322, D-424): the very plan runL0
// makes for an acceptance job (acceptanceJob: every detected root, only the
// prepare steps), so a caller outside the sandbox prepares a checkout the way
// the stage does. The stage's sandbox is offline and reads a warmed store, so
// its installs say --offline; a caller that has the network and no warm store
// (the command line, D-424) gets the same install without that flag.
func PrepareSteps(ctx context.Context, repo string, profiles []model.Profile, override map[string]model.ProfileOverride) ([]PrepareStep, error) {
	if len(profiles) == 0 {
		return nil, nil // legacy commands: nothing to prepare (acceptanceJob)
	}
	j := acceptanceJob(l0Job{Profiles: profiles, Override: override}, nil)
	var log bytes.Buffer
	steps, err := planLangSteps(ctx, Env{}, policy.Policy{}, repo, j, &log)
	if err != nil {
		return nil, err
	}
	var out []PrepareStep
	for _, st := range steps {
		if st.prepare {
			out = append(out, PrepareStep{Argv: slices.DeleteFunc(slices.Clone(st.argv), func(a string) bool { return a == "--offline" }), Dir: st.dir})
		}
	}
	return out, nil
}
