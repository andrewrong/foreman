package check

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// l0Step is one command to run: argv in dir (relative to the checkout).
type l0Step struct {
	argv    []string
	dir     string
	prepare bool
	probe   bool // a D-384 toolchain probe: failing it is the environment
	related bool // already the related tests of a suite left to CI (D-732)
}

// planLegacySteps is the L0 of a project without profiles: the configured
// commands, in the checkout root, with {affected_go_packages} resolved once.
func planLegacySteps(ctx context.Context, env Env, pol policy.Policy, r l0Job, log *bytes.Buffer) ([]l0Step, error) {
	var affected []string
	if hasPlaceholder(r.Commands) && r.All {
		affected = []string{allPackages}
		fmt.Fprintf(log, "# l0: whole project\n")
	} else if hasPlaceholder(r.Commands) {
		files, err := r.changedFiles(ctx, env)
		if err != nil {
			return nil, fmt.Errorf("check: list changed files: %w", err)
		}
		var note string
		affected, note = resolveAffected(ctx, env, pol, ".", files, r.FullOn)
		fmt.Fprintf(log, "# l0: %s\n", note)
	}
	var steps []l0Step
	for _, argv := range r.Commands {
		if hasPlaceholder([][]string{argv}) {
			if len(affected) == 0 {
				fmt.Fprintf(log, "$ %s\n# skipped: no affected Go packages\n", strings.Join(argv, " "))
				continue
			}
			argv = expand(argv, affected)
		}
		steps = append(steps, l0Step{argv: argv, dir: "."})
	}
	return steps, nil
}

// planLangSteps is the L0 of D-135: the checkout is read for its languages and
// roots, and only the roots the step changed get their profile's commands, run
// in the root's directory. Skips are written to the log (and so to l0.log).
func planLangSteps(ctx context.Context, env Env, pol policy.Policy, repo string, r l0Job, log *bytes.Buffer) ([]l0Step, error) {
	files, err := launch.TreeFiles(repo)
	if err != nil {
		return nil, fmt.Errorf("check: list checkout: %w", err)
	}
	var changed []string
	if !r.All {
		if changed, err = r.changedFiles(ctx, env); err != nil {
			return nil, fmt.Errorf("check: list changed files: %w", err)
		}
	}
	// A change that edits .gitattributes does not get to mark files generated
	// and so switch off their checks (D-701).
	var attrs []byte
	if !slices.Contains(changed, ".gitattributes") {
		attrs, _ = os.ReadFile(filepath.Join(repo, ".gitattributes")) // none is fine
	}
	det := model.Detect(r.Profiles, files, string(attrs))
	roots := det.Roots
	if o, ok := r.Override["go"]; ok && o.L0 != nil && len(roots) == 0 {
		roots = []model.Root{{Lang: "go", Dir: "."}} // a project with its own go l0 and no go.mod: legacy
	}
	plan := model.PlanL0(model.L0Spec{
		Profiles: r.Profiles, Roots: roots, Changed: changed, All: r.All, Override: r.Override, LegacyFullOn: r.FullOn,
		Generated: model.GeneratedFunc(string(attrs)),
		Exists:    func(f string) bool { _, err := os.Stat(filepath.Join(repo, f)); return err == nil },
		PM:        func(root model.Root) string { return launch.PackageManager(repo, root.Dir) },
		Declared:  func(root model.Root, kind, tool string) bool { return launch.DeclaresTool(repo, root.Dir, kind, tool) },
		MiseTools: launch.DeclaredTools(repo),
		// D-343: a project-wide step may need an untouched root's installed dependencies.
		PrepareUntouched: len(projectWideSteps(r)) > 0,
	})
	var steps []l0Step
	for _, pr := range plan {
		name := fmt.Sprintf("# l0 %s %s", pr.Root.Lang, pr.Root.Dir)
		switch {
		case pr.Untouched:
			if len(pr.Cmds) == 0 {
				fmt.Fprintf(log, "%s: untouched\n", name)
				continue
			}
			fmt.Fprintf(log, "%s: untouched, prepare only (project-wide steps follow)\n", name)
			steps = append(steps, prepareSteps(pr)...)
			continue
		case pr.Skip != "":
			fmt.Fprintf(log, "%s: skipped: %s\n", name, pr.Skip)
			// D-350: commands switched off, but project-wide steps follow.
			steps = append(steps, prepareSteps(pr)...)
			continue
		}
		fmt.Fprintf(log, "%s: %s\n", name, pr.Why)
		steps = append(steps, rootSteps(ctx, env, pol, r, pr, log)...)
	}
	// Task 375: every root's install comes before any root's commands: a go
	// command may build a typescript root (scripts/embed-pwa.sh runs vite).
	slices.SortStableFunc(steps, func(a, b l0Step) int {
		switch {
		case a.prepare == b.prepare:
			return 0
		case a.prepare:
			return -1
		}
		return 1
	})
	return steps, nil
}

// prepareSteps are the prepare commands of a root as steps.
func prepareSteps(pr model.L0Root) []l0Step {
	var steps []l0Step
	for _, c := range pr.Cmds {
		if c.Prepare {
			steps = append(steps, l0Step{argv: c.Argv, dir: pr.Root.Dir, prepare: true})
		}
	}
	return steps
}

// rootSteps turns the plan of one root into steps, resolving
// {affected_go_packages} for go (the same package judgement as D-100).
func rootSteps(ctx context.Context, env Env, pol policy.Policy, r l0Job, pr model.L0Root, log *bytes.Buffer) []l0Step {
	var cmds [][]string
	for _, c := range pr.Cmds {
		if c.Skip != "" {
			fmt.Fprintf(log, "$ %s\n# skipped: %s\n", strings.Join(c.Argv, " "), c.Skip)
			continue
		}
		cmds = append(cmds, c.Argv)
	}
	var affected []string
	if hasPlaceholder(cmds) {
		if pr.AllGo {
			affected = []string{allPackages}
		} else {
			var note string
			affected, note = resolveAffected(ctx, env, pol, pr.Root.Dir, pr.Files, nil)
			fmt.Fprintf(log, "# l0 %s %s: %s\n", pr.Root.Lang, pr.Root.Dir, note)
		}
	}
	var steps []l0Step
	if !pr.Runs() {
		// Every command skipped: nothing to install for them, but project-wide
		// steps may need the installed dependencies (D-350, as D-343).
		if len(projectWideSteps(r)) > 0 {
			return prepareSteps(pr)
		}
		return nil
	}
	for _, c := range pr.Cmds {
		if c.Skip != "" {
			continue
		}
		argv := c.Argv
		if hasPlaceholder([][]string{argv}) {
			if len(affected) == 0 {
				fmt.Fprintf(log, "$ %s\n# skipped: no affected Go packages\n", strings.Join(argv, " "))
				continue
			}
			argv = expand(argv, affected)
		}
		steps = append(steps, l0Step{argv: argv, dir: pr.Root.Dir, prepare: c.Prepare})
	}
	return steps
}
