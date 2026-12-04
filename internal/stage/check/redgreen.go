package check

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// The red-green gate (D-282): the coder writes its own tests, one behaviour at a
// time, and the program checks the history it leaves. Walking base..head:
//   - a commit that adds new tests changes test files and testdata only, and
//     those tests are red at that commit, for the right reason;
//   - only a test that carries a "covers: A<n>" marker (new behaviour, D-294) must
//     be seen red; a test without the marker is an ordinary test;
//   - the requirement has at least one covers test; an item without one does not
//     block, it is listed in the PR table and for the reviewer;
//   - the final head is green (the L0 and acceptance run the check stage does).

// CoverItem is one acceptance item of the PR body table.
type CoverItem struct{ ID, Text string }

// addedTest is a test a commit adds, with the items its covers marker names.
type addedTest struct {
	Name   string
	Covers []string
}

// commitTests are the new tests a commit adds to its test files.
func commitTests(ctx context.Context, integ *integrate.Dir, c integrate.Commit) ([]addedTest, error) {
	var added []addedTest
	for _, f := range c.Files {
		if f.Deleted || !IsTestFile(f.Path) {
			continue
		}
		now, ok, err := integ.FileAt(ctx, c.SHA, f.Path)
		if err != nil || !ok {
			return nil, err
		}
		var before map[string]bool
		if !f.Added {
			old, _, err := integ.FileAt(ctx, c.SHA+"^", f.Path)
			if err != nil {
				return nil, err
			}
			before = map[string]bool{}
			for _, t := range scanTests(f.Path, old) {
				before[t.Name] = true
			}
		}
		for _, t := range scanTests(f.Path, now) {
			if !before[t.Name] {
				added = append(added, addedTest{t.Name, t.Covers})
			}
		}
	}
	return added, nil
}

// coversTests are the added tests that carry a covers marker, by name.
func coversTests(all []addedTest) []string {
	var names []string
	for _, t := range all {
		if len(t.Covers) > 0 {
			names = append(names, t.Name)
		}
	}
	return names
}

// addedCovers maps each item to the covers tests the history base..head added,
// and each such test to the commit that added it first.
func addedCovers(ctx context.Context, integ *integrate.Dir, base, head string) (by map[string][]string, first map[string]string, err error) {
	commits, err := integ.CommitsBetween(ctx, base, head)
	if err != nil {
		return nil, nil, err
	}
	by, first = map[string][]string{}, map[string]string{}
	for _, c := range commits {
		tests, err := commitTests(ctx, integ, c)
		if err != nil {
			return nil, nil, err
		}
		for _, t := range tests {
			if _, ok := first[t.Name]; !ok {
				first[t.Name] = short(c.SHA)
			}
			for _, id := range t.Covers {
				if !slices.Contains(by[id], t.Name) {
					by[id] = append(by[id], t.Name)
				}
			}
		}
	}
	return by, first, nil
}

// UncoveredItems are the acceptance items (of ids, in order) that no covers test
// added in base..head names (D-294): they rely on existing tests, CI or review.
func UncoveredItems(ctx context.Context, integ *integrate.Dir, base, head string, ids []string) ([]string, error) {
	by, _, err := addedCovers(ctx, integ, base, head)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		if len(by[id]) == 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// testCommit is a commit that adds covers tests (and test files only).
type testCommit struct {
	c     integrate.Commit
	tests []string // the covers tests it adds
}

// redGreen is the gate's verdict over base..head. A rejection is a check_fail
// whose detail lists every offending commit and what to change (D-294); bad is
// false when the history is sound.
func redGreen(ctx context.Context, env Env, r Request, head, base string) (ev model.Event, bad bool, err error) {
	findings, testCommits, err := scanHistory(ctx, env, r, base, head)
	if err != nil {
		return ev, false, err
	}
	var logs string
	for _, tc := range testCommits {
		f, tail, res, err := judgeTestCommit(ctx, env, r, base, tc)
		if err != nil || res != nil {
			if res == nil {
				return ev, true, err
			}
			return *res, true, err
		}
		if f != "" {
			findings = append(findings, f)
			if logs == "" {
				logs = tail
			}
		}
	}
	if len(findings) > 0 {
		return rejectGate(head, findings, logs), true, nil
	}
	return ev, false, nil
}

// scanHistory reads the commits of base..head: it lists the structural violations
// (a mixed commit, no covers test at all) and returns the commits whose red
// check still has to be run.
func scanHistory(ctx context.Context, env Env, r Request, base, head string) ([]string, []testCommit, error) {
	commits, err := env.Integ.CommitsBetween(ctx, base, head)
	if err != nil {
		return nil, nil, fmt.Errorf("red-green: commits: %w", err)
	}
	var findings []string
	var testCommits []testCommit
	anyCovers := false
	for _, c := range commits {
		tests, err := commitTests(ctx, env.Integ, c)
		if err != nil {
			return nil, nil, fmt.Errorf("red-green: tests of %s: %w", short(c.SHA), err)
		}
		covers := coversTests(tests)
		anyCovers = anyCovers || len(covers) > 0
		if c.Squash || len(covers) == 0 { // the program's own squash of a judged round; a commit of plain tests
			continue
		}
		var other []string
		for _, f := range c.Files {
			if !IsTestFile(f.Path) {
				other = append(other, f.Path)
			}
		}
		if len(other) > 0 {
			findings = append(findings, fmt.Sprintf("commit %s (%s) adds tests (%s) together with non-test files (%s): a commit that adds tests may contain test files only, so the test is seen failing before the production code exists. Split it: commit the tests alone first (red), then the production code",
				short(c.SHA), c.Subject, strings.Join(covers, ", "), strings.Join(other, ", ")))
			continue
		}
		testCommits = append(testCommits, testCommit{c, covers})
	}
	if !anyCovers && len(r.RedGreen) > 0 {
		findings = append(findings, fmt.Sprintf("the history adds no test with a `covers: A<n>` marker (the requirement has %s): the new behaviour needs at least one test that asserts it, committed alone while red, with a marker comment `covers: A<n>` (`// covers: A1` in Go, `# covers: A1` in Python)", strings.Join(r.RedGreen, ", ")))
	}
	return findings, testCommits, nil
}

// judgeTestCommit runs the L0 at a test commit and says what is wrong with it:
// the finding (empty when the commit is red for the right reason) and the log
// tail behind it. A non-nil event is an infra result that ends the gate.
func judgeTestCommit(ctx context.Context, env Env, r Request, base string, tc testCommit) (finding, tail string, infra *model.Event, err error) {
	var failed []string
	j := l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: tc.c.SHA, Base: base, Commands: r.Commands, FullOn: r.FullOn,
		Profiles: r.Profiles, Override: r.Override, Nice: true, Failed: &failed}
	res, err := runL0(ctx, env, j)
	if err != nil {
		return "", "", &res, err
	}
	names, at := strings.Join(tc.tests, ", "), fmt.Sprintf("commit %s (%s)", short(tc.c.SHA), tc.c.Subject)
	switch res.Name {
	case model.EventCheckPass:
		return fmt.Sprintf("test %s added in %s already passes at that commit: it passed before the change. If it only protects existing behaviour, remove the covers marker (it is then an ordinary test); if it asserts new behaviour, it must fail first: write the test, run it red, commit it alone, then the production code",
			names, at), "", nil, nil
	case model.EventCheckFail:
		if redAtCommit(res, tc.tests) {
			return "", "", nil, nil
		}
		out := lastCommandOutput(res.LogTail)
		if !isTestRun(failed) && !testOutput.MatchString(out) && !pytestBroken.MatchString(out) && !pytestNoPytest.MatchString(out) {
			return fmt.Sprintf("%s adds %s but its L0 command `%s` failed, which is not a test failure (lint, build or another check): %s. Fix that in the commit; the red check of this commit could not be judged",
				at, names, commandText(failed), failureLocations(out)), res.LogTail, nil, nil
		}
		return fmt.Sprintf("%s adds %s but they do not fail for the right reason: the commit must fail on an added test's assertion or on a symbol the production code does not have yet",
			at, names), res.LogTail, nil, nil
	}
	return "", "", &res, nil // infra: the environment, not the history
}

// isTestRun says whether the failed L0 command is a test runner.
func isTestRun(argv []string) bool {
	for i, a := range argv {
		if a == "pytest" || strings.HasSuffix(a, "/pytest") || (a == "test" && i > 0) || a == "jest" || a == "vitest" {
			return true
		}
	}
	return len(argv) == 0
}

func commandText(argv []string) string {
	s := strings.Join(argv, " ")
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100]) + "..."
	}
	return s
}

// testOutput are the lines a test runner writes (go test, pytest).
var testOutput = regexp.MustCompile(`(?m)^(?:--- FAIL|FAIL\s|ok\s|FAILED |ERROR |=+ .*(?:passed|failed|error|no tests ran)|collected \d+)`)

// lastCommandOutput is the log after the last "$ command" line: the output of
// the command that failed.
func lastCommandOutput(log string) string {
	if i := strings.LastIndex(log, "\n$ "); i >= 0 {
		rest := log[i+1:]
		if j := strings.Index(rest, "\n"); j >= 0 {
			return rest[j+1:]
		}
		return ""
	}
	return log
}

var locationLine = regexp.MustCompile(`^\S+\.\w+:\d+(?::\d+)?:\s`)

// failureLocations are the first "file:line: message" lines of a failing log,
// or its last line when it has none.
func failureLocations(log string) string {
	var locs []string
	lines := strings.Split(strings.TrimRight(log, "\n"), "\n")
	for _, l := range lines {
		if locationLine.MatchString(l) && len(locs) < 5 {
			locs = append(locs, strings.TrimSpace(l))
		}
	}
	if len(locs) == 0 && len(lines) > 0 {
		return strings.TrimSpace(lines[len(lines)-1])
	}
	return strings.Join(locs, "; ")
}

// redAtCommit: the failure names an added test, or (no test ran) is the
// compiler's or the interpreter's words for a symbol that does not exist yet.
func redAtCommit(ev model.Event, added []string) bool {
	for _, f := range ev.FailingTests {
		f = strings.SplitN(f, "/", 2)[0]
		for _, a := range added {
			if f == a || strings.HasSuffix(f, "::"+a) || strings.HasSuffix(f, "."+a) {
				return true
			}
		}
	}
	return len(ev.FailingTests) == 0 && redForRightReason(ev)
}

func rejectGate(head string, findings []string, log string) model.Event {
	detail := "red-green history (D-282):\n- " + strings.Join(findings, "\n- ")
	return model.Event{Name: model.EventCheckFail, Head: head, Detail: detail, LogTail: logTail(detail + "\n" + log)}
}

// NoNewTest is the PR table cell of an item no covers test of the history names.
const NoNewTest = "无新测试：依赖既有测试/CI 或评审判断"

// CoverageTable is the PR body table "验收条目 → 测试 → 先红提交 → 最终绿" of the
// session history base..head, built from the same git data the gate walks.
func CoverageTable(ctx context.Context, integ *integrate.Dir, base, head string, items []CoverItem) (string, error) {
	covered, first, err := addedCovers(ctx, integ, base, head)
	if err != nil {
		return "", err
	}
	cell := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ") }
	var b strings.Builder
	b.WriteString("| 验收条目 | 内容 | 测试 | 先红提交 | 最终绿 |\n| --- | --- | --- | --- | --- |\n")
	for _, it := range items {
		tests := append([]string(nil), covered[it.ID]...)
		sort.Strings(tests)
		var commits []string
		for _, t := range tests {
			commits = append(commits, first[t])
		}
		list, verdict := strings.Join(tests, ", "), "✅"
		if len(tests) == 0 {
			list, verdict = NoNewTest, "➖"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", it.ID, cell(it.Text), cell(list), strings.Join(commits, ", "), verdict)
	}
	return b.String(), nil
}
