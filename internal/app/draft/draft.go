// Package draft is `foreman draft check|submit|fake` (D-372, D-420, D-666): the inbox's own
// judgement of a draft file, its acceptance commands on a clean checkout of the
// base branch, and the delivery into the inbox. cmd/foreman only parses the
// command line and supplies the home (D-469).
package draft

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/migrate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const draftUsage = "usage: foreman draft check <file>... | draft submit <file> | draft fake [--keep <field>]... [--jsonl] <file|->"

// Run is `foreman draft check <file>...`, the inbox's own judgement of
// each draft, read-only, so an agent can fix a draft before delivering it, and
// `foreman draft submit <file>`, the same judgement followed by the delivery
// into the inbox (D-372). Exit 0: all valid (warnings, D-276, do not change
// it) and, for submit, delivered; 1: some invalid or the delivery refused; 2:
// usage or file error. home is the foreman home ("" when there is none) and
// acc the acceptance environment (D-420).
func Run(home string, acc rehearse.Acc, args []string, stdout, stderr io.Writer) int {
	return run(HomeJudge, home, acc, args, stdout, stderr)
}

func run(judges func(home, project string) Judge, home string, acc rehearse.Acc, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "fake" {
		return fakeCommand(judges, home, os.Stdin, args[1:], stdout, stderr)
	}
	submit := len(args) == 2 && args[0] == "submit"
	if !submit && (len(args) < 2 || args[0] != "check") {
		fmt.Fprintln(stderr, draftUsage)
		return 2
	}
	if submit && home == "" {
		fmt.Fprintln(stderr, "foreman draft submit: FOREMAN_HOME is not set")
		return 1
	}
	files := args[1:]
	raws := make([][]byte, len(files))
	for i, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(stderr, "foreman draft %s: %v\n", args[0], err)
			return 2
		}
		raws[i] = raw
	}
	c := draftReport{out: stdout, home: home, acc: acc}
	c.check, c.inbox, c.skipped = draftChecker(judges, home)
	if home != "" {
		c.eff, _ = schema.Load(home) // unreadable config: the checker already said so, the wiring rule stays off
	}
	code := 0
	for i, f := range files {
		if !c.file(f, raws[i]) {
			code = 1
		}
	}
	for _, s := range c.skipped {
		fmt.Fprintf(stdout, "skipped: %s\n", s)
	}
	if !submit || code != 0 {
		return code
	}
	return deliverDraft(home, files[0], raws[0], stdout, stderr)
}

// deliverDraft is the second half of `draft submit`, for a draft that passed
// the check.
func deliverDraft(home, file string, raw []byte, stdout, stderr io.Writer) int {
	var id string
	if d, err := validate.DecodeDraft(raw); err == nil {
		id = d.ReqID
	}
	files, problems := designFiles(filepath.Dir(file), raw)
	if len(problems) > 0 { // the files changed since the check
		fmt.Fprintf(stderr, "foreman draft submit: %s\n", strings.Join(problems, "; "))
		return 1
	}
	path, err := DeliverWithFiles(home, id, raw, files)
	if err != nil {
		fmt.Fprintf(stderr, "foreman draft submit: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: delivered to %s\n", file, path)
	return 0
}

// draftReport is what judging one draft file after another needs.
type draftReport struct {
	check   func(context.Context, []byte) []string
	inbox   *lifecycle.Drafts // for the module overlaps; may be nil
	eff     *schema.Effective // for the wiring rule; may be nil
	skipped []string
	home    string
	acc     rehearse.Acc
	out     io.Writer
}

// file prints the judgement of one draft and reports whether it is valid.
func (c draftReport) file(f string, raw []byte) bool {
	problems := c.check(context.Background(), raw)
	files, designProblems := designFiles(filepath.Dir(f), raw)
	problems = append(problems, designProblems...)
	if d, err := validate.DecodeDraft(raw); err == nil {
		problems = append(problems, privateFiles(c.home, d, files)...)
	}
	for _, p := range problems {
		fmt.Fprintf(c.out, "%s: %s\n  hint: %s\n", f, p, draftHint(p))
	}
	if len(problems) == 0 {
		fmt.Fprintf(c.out, "%s: ok\n", f)
	}
	// Command items run on a clean checkout of the base branch (D-420); a
	// failure there is shown, only an unbuildable environment fails the check.
	ok := len(problems) == 0
	if ok {
		if d, err := validate.DecodeDraft(raw); err == nil {
			ok = runAcceptance(c.acc, context.Background(), c.out, f, d, c.eff, c.home)
		}
	}
	// Warnings never change the exit code.
	warnings := lifecycle.DraftWarnings(raw, wiringOf(raw, c.eff))
	warnings = append(warnings, nodeInstallWarnings(raw)...)
	var err, bundleErr error
	if c.inbox != nil {
		var overlaps, bundles []string
		overlaps, err = c.inbox.OverlapWarnings(context.Background(), raw)
		bundles, bundleErr = c.inbox.BundleWarnings(context.Background(), raw)
		warnings = append(append(warnings, overlaps...), bundles...)
	}
	for _, w := range warnings {
		fmt.Fprintf(c.out, "%s: warning: %s\n", f, w)
	}
	if err != nil {
		fmt.Fprintf(c.out, "%s: skipped: module overlap check (%s)\n", f, firstLine(err.Error()))
	}
	if bundleErr != nil {
		fmt.Fprintf(c.out, "%s: skipped: bundle suggestion check (%s)\n", f, firstLine(bundleErr.Error()))
	}
	return ok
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
	_, p, ok := projectNamed(d.ReqID, eff)
	if !ok {
		return lifecycle.Wiring{}
	}
	return lifecycle.Wiring{Modules: p.Draft.WiringModules, Inputs: p.Draft.InputModules}
}

// projectNamed is the project a req_id belongs to, with its name.
func projectNamed(reqID string, eff *schema.Effective) (string, schema.Project, bool) {
	names := make([]string, 0, len(eff.Projects))
	for n := range eff.Projects {
		names = append(names, n)
	}
	name, ok := lifecycle.ResolveIn(names)(reqID)
	if !ok {
		return "", schema.Project{}, false
	}
	return name, eff.Projects[name], true
}

// draftChecker returns the inbox's check over what the home offers, read-only,
// the Drafts that look for module overlaps (nil without a config; the inbox
// only without a database) and the checks it had to skip.
func draftChecker(judges func(home, project string) Judge, home string) (func(context.Context, []byte) []string, *lifecycle.Drafts, []string) {
	skip := "req_id prefix, req_id reuse, after and module overlap checks (FOREMAN_HOME is not set)"
	if home == "" {
		return bare(judges, ""), nil, []string{skip}
	}
	eff, err := schema.Load(home)
	if err != nil {
		return bare(judges, home), nil, []string{"req_id prefix, req_id reuse, after and module overlap checks (config unreadable: " + firstLine(err.Error()) + ")"}
	}
	names := make([]string, 0, len(eff.Projects))
	for n := range eff.Projects {
		names = append(names, n)
	}
	sort.Strings(names)
	deps := lifecycle.Deps{Home: home, Names: func() []string { return names }, Resolve: lifecycle.ResolveIn(names),
		L0Env: func(project string) validate.LocalEnv {
			return validate.LocalEnv{PrivacyCheck: PrivacyCheck(home, project), SampleCheck: SampleCheck(judges(home, project))}
		}}
	db, err := sqlite.OpenReadOnly(filepath.Join(home, "db"), migrate.Work)
	if err != nil {
		return prefixOnly(judges, home, names), lifecycle.New(deps), []string{"req_id reuse, after and stored-requirement module overlap checks (database not readable: " + firstLine(err.Error()) + ")"}
	}
	deps.DB = db
	dr := lifecycle.New(deps)
	return dr.CheckDraft, dr, nil
}

// bare is the check of the file alone, with the terms lists of home.
func bare(judges func(home, project string) Judge, home string) func(context.Context, []byte) []string {
	return func(_ context.Context, raw []byte) []string {
		d, err := validate.DecodeDraft(raw)
		if err != nil {
			return []string{err.Error()}
		}
		project := model.ProjectOf(d.ReqID)
		env := validate.LocalEnv{PrivacyCheck: PrivacyCheck(home, project), SampleCheck: SampleCheck(judges(home, project))}
		problems, _, _ := validate.DraftFor(d, env)
		return problems
	}
}

// prefixOnly adds the req_id prefix rule, which needs only the project names.
func prefixOnly(judges func(home, project string) Judge, home string, names []string) func(context.Context, []byte) []string {
	check := bare(judges, home)
	return func(ctx context.Context, raw []byte) []string {
		problems := check(ctx, raw)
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
	case strings.Contains(problem, "E-ACC.cmd_parse"):
		return "the acceptance command is not valid shell: fix the unbalanced quote, bracket or operator named in the message"
	case strings.Contains(problem, "E-SPEC.input.private"):
		return "capture the real shape, then replace every private value with an invented one before it goes into the draft (D-649)"
	case strings.Contains(problem, fakeCode):
		return fakeFix + "; a sample that is not JSON goes in sample_unavailable (real values must never enter a requirement; D-666)"
	case strings.Contains(problem, "E-SPEC.input."):
		return "give each inputs entry a real sample (at most 32 KiB each, 128 KiB in all), or sample_unavailable with the reason (skill: 外部输入要附真实样本)"
	case strings.Contains(problem, "E-SPEC.design."):
		return "design paths are relative to the draft file; attach html, css, svg, png or jpg files of at most 2 MiB each (12 files, 8 MiB in all), with plain unique file names"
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
