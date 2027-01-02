package suite

import (
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

// Runs is what the daemon keeps about whole test suites (D-731): the host's one
// slot for running one, and the passes of its own runs by tree. It is an
// interface because this package is pure and stage/check may not import
// app/stages, whose SuiteRuns keeps them in the database.
type Runs interface {
	// Slot waits until no other whole suite runs on the host.
	Slot(ctx context.Context) (release func(), err error)
	// Passed tells which run passed the suite of key on tree, if one still counts.
	Passed(ctx context.Context, tree, key string) (by string, ok bool)
	Record(ctx context.Context, tree, key, runID string)
	// Forget drops every pass recorded for tree.
	Forget(ctx context.Context, tree string)
	// Cover reports the CI jobs that run the whole suite of c on a pull request,
	// and records that integrate and merge require them (D-732).
	Cover(ctx context.Context, c Claim) (jobs []string, why string, err error)
}

// Claim is one whole suite asked to be left to CI.
type Claim struct {
	Req  string // the requirement (id or branch); "": nothing is recorded
	Dir  string
	Argv []string
	// Base is the commit the change is compared with ("": no change, as in a
	// health check) and Head the one checked.
	Base, Head string
}

// Step applies Runs to one command of a run on a tree.
type Step struct {
	Dir   string
	Argv  []string
	Files []string // of the whole checkout
	Tools string   // what the checkout's tools resolved to
	Tree  string   // "" keeps and reuses nothing
	RunID string
	// Unkept runs take the slot but neither reuse nor record a pass (an
	// acceptance command, D-238).
	Unkept bool
}

// Enter is called before the command. reused names the earlier run of foreman's
// own that passed exactly this suite on exactly this tree, so it is not run
// again; otherwise done is called with the command's outcome.
func (s Step) Enter(ctx context.Context, runs Runs, log io.Writer) (reused string, done func(passed, failed bool), err error) {
	forget := func(failed bool) {
		if failed && s.Tree != "" && Tests(s.Argv) {
			runs.Forget(ctx, s.Tree)
		}
	}
	if !Whole(s.Argv, Under(s.Files, s.Dir)) {
		return "", func(_, failed bool) { forget(failed) }, nil
	}
	key, keep := Key(s.Dir, s.Argv, s.Tools), s.Tree != "" && !s.Unkept
	passed := func() string {
		if !keep {
			return ""
		}
		by, ok := runs.Passed(ctx, s.Tree, key)
		if !ok {
			return ""
		}
		fmt.Fprintf(log, "# not run again: this suite passed on tree %s in %s (D-731)\n", s.Tree, by)
		return strings.Join(s.Argv, " ") + " 复用了 " + by + " 的通过结果"
	}
	if by := passed(); by != "" {
		return by, nil, nil
	}
	release, err := runs.Slot(ctx) // before the command's time limit starts
	if err != nil {
		return "", nil, fmt.Errorf("wait for the host's full-suite slot: %w", err)
	}
	if by := passed(); by != "" { // another run finished this tree while this one waited
		release()
		return by, nil, nil
	}
	return "", func(ok, failed bool) {
		release()
		if ok && keep {
			runs.Record(ctx, s.Tree, key, s.RunID)
		}
		forget(failed)
	}, nil
}

// Under are the files below dir, relative to it.
func Under(files []string, dir string) []string {
	if dir = path.Clean(dir); dir == "." {
		return slices.Clone(files)
	}
	var out []string
	for _, f := range files {
		if rel, ok := strings.CutPrefix(f, dir+"/"); ok {
			out = append(out, rel)
		}
	}
	return out
}
