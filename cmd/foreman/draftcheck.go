package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/migrate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const draftCheckUsage = "usage: foreman draft check <file>..."

// runDraft is `foreman draft check <file>...`: the inbox's own judgement of
// each draft, read-only, so an agent can fix a draft before dropping it in the
// inbox. Exit 0: all valid (warnings, D-276, do not change it); 1: some
// invalid; 2: usage or file error.
func runDraft(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 || args[0] != "check" {
		fmt.Fprintln(stderr, draftCheckUsage)
		return 2
	}
	files := args[1:]
	raws := make([][]byte, len(files))
	for i, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(stderr, "foreman draft check: %v\n", err)
			return 2
		}
		raws[i] = raw
	}
	home := os.Getenv("FOREMAN_HOME")
	dr, skipped := draftChecker(home)
	var eff *schema.Effective
	if home != "" {
		eff, _ = schema.Load(home) // unreadable config: the checker already said so, the wiring rule stays off
	}
	code := 0
	for i, f := range files {
		problems := dr(context.Background(), raws[i])
		for _, p := range problems {
			fmt.Fprintf(stdout, "%s: %s\n  hint: %s\n", f, p, draftHint(p))
			code = 1
		}
		if len(problems) == 0 {
			fmt.Fprintf(stdout, "%s: ok\n", f)
		}
		// The command line has no check sandbox: the programs of command items
		// are resolved only by the daemon's inbox (D-309). Say so, never reject.
		if d, err := validate.DecodeDraft(raws[i]); err == nil && len(problems) == 0 {
			if n := lifecycle.ProgramSkipNote(d, "the check sandbox is only reachable from the daemon's inbox, which rejects such a draft with E-ACC.cmd_missing"); n != "" {
				fmt.Fprintf(stdout, "%s: skipped: %s\n", f, n)
			}
		}
		// Warnings never change the exit code.
		for _, w := range lifecycle.DraftWarnings(raws[i], wiringOf(raws[i], eff)) {
			fmt.Fprintf(stdout, "%s: warning: %s\n", f, w)
		}
	}
	for _, s := range skipped {
		fmt.Fprintf(stdout, "skipped: %s\n", s)
	}
	return code
}

// wiringOf is the [draft] wiring config (D-305) of the project the draft's
// req_id belongs to; zero (rule off) without config or project.
func wiringOf(raw []byte, eff *schema.Effective) lifecycle.Wiring {
	if eff == nil {
		return lifecycle.Wiring{}
	}
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return lifecycle.Wiring{}
	}
	names := make([]string, 0, len(eff.Projects))
	for n := range eff.Projects {
		names = append(names, n)
	}
	name, ok := lifecycle.ResolveIn(names)(d.ReqID)
	if !ok {
		return lifecycle.Wiring{}
	}
	p := eff.Projects[name].Draft
	return lifecycle.Wiring{Modules: p.WiringModules, Inputs: p.InputModules}
}

// draftChecker returns the inbox's check over what the home offers, read-only,
// and the checks it had to skip.
func draftChecker(home string) (func(context.Context, []byte) []string, []string) {
	skip := "req_id prefix, req_id reuse and after checks (FOREMAN_HOME is not set)"
	if home == "" {
		return bare, []string{skip}
	}
	eff, err := schema.Load(home)
	if err != nil {
		return bare, []string{"req_id prefix, req_id reuse and after checks (config unreadable: " + firstLine(err.Error()) + ")"}
	}
	names := make([]string, 0, len(eff.Projects))
	for n := range eff.Projects {
		names = append(names, n)
	}
	sort.Strings(names)
	deps := lifecycle.Deps{Home: home, Names: func() []string { return names }, Resolve: lifecycle.ResolveIn(names)}
	db, err := sqlite.OpenReadOnly(filepath.Join(home, "db"), migrate.Work)
	if err != nil {
		return prefixOnly(names), []string{"req_id reuse and after checks (database not readable: " + firstLine(err.Error()) + ")"}
	}
	deps.DB = db
	dr := lifecycle.New(deps)
	return dr.CheckDraft, nil
}

// bare is the check of the file alone.
func bare(_ context.Context, raw []byte) []string {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return []string{err.Error()}
	}
	problems, _, _ := validate.Draft(d)
	return problems
}

// prefixOnly adds the req_id prefix rule, which needs only the project names.
func prefixOnly(names []string) func(context.Context, []byte) []string {
	return func(ctx context.Context, raw []byte) []string {
		problems := bare(ctx, raw)
		if d, err := validate.DecodeDraft(raw); err == nil {
			if p := lifecycle.ReqIDPrefixProblem(d.ReqID, names); p != "" {
				problems = append(problems, p)
			}
		}
		return problems
	}
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

var ruleCode = regexp.MustCompile(`\[(E-[A-Z]+\.[A-Za-z_.]+)\]|\((E-[A-Z]+\.[A-Za-z_]+)\)`)

// draftHint is a one-line fix hint for a problem.
func draftHint(problem string) string {
	switch {
	case strings.Contains(problem, "E-ACC.cmd_missing"):
		return "the program is not on the check environment's PATH: run it through the project's runner (for example `uv run pytest ...`) or use a program the check environment provides"
	case strings.Contains(problem, "max_len"), strings.Contains(problem, "characters, at most"):
		return "shorten the field; limits count characters, not bytes (title 80, goal 500, single_step goal 300)"
	case strings.Contains(problem, ".ears.rule"):
		return "start the sentence with one of the five EARS forms (see the skill's EARS section), on one line"
	case strings.Contains(problem, ".required"), strings.Contains(problem, "required"):
		return "fill in the missing field"
	case strings.Contains(problem, ".enum"), strings.Contains(problem, "is not one of"):
		return "use one of the allowed values listed in the skill"
	case strings.HasPrefix(problem, "draft.json:"):
		return "the file must be one JSON object with only the documented fields, no comments"
	case strings.HasPrefix(problem, "req_id:"):
		return "use R-<project>-<n> with an unused number"
	case strings.HasPrefix(problem, "single_step"):
		return "size s needs single_step with goal, acceptance ids from spec.outcome, and touches"
	case ruleCode.MatchString(problem):
		return "see the rule named in brackets in spec/design/entities.yaml"
	}
	return "see skills/foreman-submit/SKILL.md"
}
