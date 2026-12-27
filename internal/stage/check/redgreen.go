package check

import (
	"context"
	"fmt"
	"go/build/constraint"
	"path"
	"regexp"
	"runtime"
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

// addedTest is a test a commit adds. Its identity is package directory plus name,
// whatever file it sits in (a rename or a move to another file is not new).
type addedTest struct {
	Key, Name string
	Tagged    bool // in a Go file L0 does not build: a build constraint no default tag meets
}

func testKey(file, name string) string { return path.Dir(file) + "\x00" + name }

// commitTests are the new tests a commit adds to its test files.
func commitTests(ctx context.Context, integ *integrate.Dir, c integrate.Commit) ([]addedTest, error) {
	before := map[string]bool{}
	type src struct{ path, body string }
	var now []src
	for _, f := range c.Files {
		if !IsTestFile(f.Path) {
			continue
		}
		if !f.Added { // the old text of a modified or deleted file: its tests existed before
			old, _, err := integ.FileAt(ctx, c.SHA+"^", f.Path)
			if err != nil {
				return nil, err
			}
			for _, t := range scanTests(f.Path, old) {
				before[testKey(f.Path, t.Name)] = true
			}
		}
		if f.Deleted {
			continue
		}
		body, ok, err := integ.FileAt(ctx, c.SHA, f.Path)
		if err != nil || !ok {
			return nil, err
		}
		now = append(now, src{f.Path, body})
	}
	var added []addedTest
	for _, s := range now {
		for _, t := range scanTests(s.path, s.body) {
			if k := testKey(s.path, t.Name); !before[k] {
				added = append(added, addedTest{k, t.Name, taggedOut(s.path, s.body)})
			}
		}
	}
	return added, nil
}

// taggedOut says whether a Go test file carries a //go:build constraint that the
// default tags of the L0 run do not meet (for example //go:build pg).
func taggedOut(file, src string) bool {
	if path.Ext(file) != ".go" {
		return false
	}
	for _, l := range strings.Split(src, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "package ") {
			return false
		}
		if !constraint.IsGoBuild(l) {
			continue
		}
		expr, err := constraint.Parse(l)
		if err != nil {
			return false
		}
		return !expr.Eval(func(tag string) bool {
			return tag == runtime.GOOS || tag == runtime.GOARCH || tag == "gc" || tag == "cgo" ||
				strings.HasPrefix(tag, "go1.") || (tag == "unix" && runtime.GOOS != "windows" && runtime.GOOS != "js")
		})
	}
	return false
}

// history is base..head read once: the tests each commit adds, the commit that
// added each first, and the covers markers the tests carry at the head, which
// decide what the gate asks of the history (D-295).
type history struct {
	commits []integrate.Commit
	added   [][]addedTest
	first   map[string]string   // test key -> short sha of the commit that added it first
	covers  map[string][]string // test key -> items its marker names at the head
}

func loadHistory(ctx context.Context, integ *integrate.Dir, base, head string) (*history, error) {
	commits, err := integ.CommitsBetween(ctx, base, head)
	if err != nil {
		return nil, fmt.Errorf("red-green: commits: %w", err)
	}
	h := &history{commits: commits, first: map[string]string{}, covers: map[string][]string{}}
	files := map[string]bool{}
	for _, c := range commits {
		tests, err := commitTests(ctx, integ, c)
		if err != nil {
			return nil, fmt.Errorf("red-green: tests of %s: %w", short(c.SHA), err)
		}
		h.added = append(h.added, tests)
		for _, t := range tests {
			if _, ok := h.first[t.Key]; !ok {
				h.first[t.Key] = short(c.SHA)
			}
		}
		for _, f := range c.Files {
			if IsTestFile(f.Path) {
				files[f.Path] = true
			}
		}
	}
	for f := range files {
		body, ok, err := integ.FileAt(ctx, head, f)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, t := range scanTests(f, body) {
			if len(t.Covers) > 0 {
				k := testKey(f, t.Name)
				h.covers[k] = append(h.covers[k], t.Covers...)
			}
		}
	}
	return h, nil
}

// coversAdded are the tests of commit i that the head still marks as covering an
// item, split into those L0 runs and those in a build-tagged file.
func (h *history) coversAdded(i int, ci []CIItem) (run, tagged []string, hasCI bool) {
	for _, t := range h.added[i] {
		switch {
		case len(h.covers[t.Key]) == 0:
		case t.Tagged && onlyCI(h.covers[t.Key], ci):
			hasCI = true // D-296: CI judges it; counts as covering, never reported
		case t.Tagged:
			tagged = append(tagged, t.Name)
		default:
			run = append(run, t.Name)
		}
	}
	return run, tagged, hasCI
}

func onlyCI(ids []string, ci []CIItem) bool {
	return len(ids) > 0 && !slices.ContainsFunc(ids, func(id string) bool {
		return !slices.ContainsFunc(ci, func(c CIItem) bool { return c.ID == id })
	})
}

func nameOf(key string) string { return key[strings.Index(key, "\x00")+1:] }

// addedCovers maps each item to the covers tests (by the markers at the head) the
// history base..head added, and each such test name to the commit that added it first.
func addedCovers(ctx context.Context, integ *integrate.Dir, base, head string) (by map[string][]string, first map[string]string, err error) {
	h, err := loadHistory(ctx, integ, base, head)
	if err != nil {
		return nil, nil, err
	}
	by, first = map[string][]string{}, map[string]string{}
	for k, c := range h.first {
		first[nameOf(k)] = c
		for _, id := range h.covers[k] {
			if !slices.Contains(by[id], nameOf(k)) {
				by[id] = append(by[id], nameOf(k))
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

// redGreen is the proof of how the history got green. It is advisory (D-300): the
// result is the warning text (empty when the history is sound) for the check's
// note, which the reviewer reads, never a failure. A non-nil event is an infra
// result of an L0 run at a test commit and ends the check.
func redGreen(ctx context.Context, env Env, r Request, head, base string) (warning string, infra *model.Event, err error) {
	findings, testCommits, err := scanHistory(ctx, env, r, base, head)
	if err != nil {
		return "", nil, err
	}
	for _, tc := range testCommits {
		f, res, err := judgeTestCommit(ctx, env, r, base, tc)
		if err != nil || res != nil {
			return "", res, err
		}
		if f != "" {
			findings = append(findings, f)
		}
	}
	if len(findings) == 0 {
		return "", nil, nil
	}
	return warningText(findings, noRedReasons(ctx, env, base, head)), nil, nil
}

// maxWarning bounds the warning kept in the check's run note.
const maxWarning = 4000

// warningText is one RedGreenWarning line per finding, then the coder's `No-Red:`
// reasons (D-300), cut to maxWarning.
func warningText(findings, reasons []string) string {
	var lines []string
	for _, f := range findings {
		lines = append(lines, RedGreenWarning+f)
	}
	for _, why := range reasons {
		lines = append(lines, NoRedLine+why)
	}
	s := strings.Join(lines, "\n")
	if r := []rune(s); len(r) > maxWarning {
		s = string(r[:maxWarning]) + "..."
	}
	return s
}

// NoRedKey is the commit trailer in which the coder says why a test could not be
// seen red (D-300); NoRedLine is how the reason reads in the warning.
const (
	NoRedKey  = model.NoRedKey
	NoRedLine = model.NoRedLine
)

func noRedReasons(ctx context.Context, env Env, base, head string) []string {
	rs, _ := env.Integ.TrailerLines(ctx, base+".."+head, NoRedKey) // the reason is a courtesy: an unreadable log loses only it
	return rs
}

// scanHistory reads the commits of base..head: it lists the structural violations
// (a mixed commit, a covers test L0 does not run, no covers test at all) and
// returns the commits whose red check still has to be run. Only the tests that
// still carry a covers marker at the head are judged (D-295).
func scanHistory(ctx context.Context, env Env, r Request, base, head string) ([]string, []testCommit, error) {
	h, err := loadHistory(ctx, env.Integ, base, head)
	if err != nil {
		return nil, nil, err
	}
	var findings []string
	var testCommits []testCommit
	anyCovers := false
	for i, c := range h.commits {
		covers, tagged, hasCI := h.coversAdded(i, r.CIItems)
		anyCovers = anyCovers || len(covers)+len(tagged) > 0 || hasCI
		if c.Squash || len(covers)+len(tagged) == 0 { // the program's own squash of a judged round; a commit of plain tests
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
				short(c.SHA), c.Subject, strings.Join(append(covers, tagged...), ", "), strings.Join(other, ", ")))
			continue
		}
		if len(tagged) > 0 {
			findings = append(findings, fmt.Sprintf("commit %s (%s) adds covers test %s in a file with a build tag: it is not run by L0 (a build tag such as `//go:build pg` is not set), so it was never seen failing and cannot be red evidence. A test that needs a real external environment (a database, a service) runs only in CI. Put the covers marker on a test that needs no external environment, for example one against a fake, and keep the tagged test as an ordinary test",
				short(c.SHA), c.Subject, strings.Join(tagged, ", ")))
		}
		if len(covers) > 0 {
			testCommits = append(testCommits, testCommit{c, covers})
		}
	}
	if !anyCovers && len(r.RedGreen) > 0 {
		findings = append(findings, fmt.Sprintf("the history adds no test with a `covers: A<n>` marker (the requirement has %s): the new behaviour needs at least one test that asserts it, committed alone while red, with a marker comment `covers: A<n>` (`// covers: A1` in Go, `# covers: A1` in Python); the marker must still be on the test at the final head", strings.Join(r.RedGreen, ", ")))
	}
	return findings, testCommits, nil
}

// judgeTestCommit runs the L0 at a test commit, its test commands narrowed to
// the added tests or left out (D-640, D-655), and returns the finding, empty when
// it is red for the right reason. A non-nil event is infra and ends the gate.
func judgeTestCommit(ctx context.Context, env Env, r Request, base string, tc testCommit) (finding string, infra *model.Event, err error) {
	var failed []string
	var out string
	n := &replayNarrowing{tests: tc.tests, files: testPaths(tc.c)}
	j := l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: tc.c.SHA, Base: base, Commands: r.Commands, FullOn: r.FullOn,
		Profiles: r.Profiles, Override: r.Override, Nice: true, Failed: &failed, JudgingTests: true, Replay: n, Log: &out}
	res, err := runL0(ctx, env, j)
	if err != nil {
		return "", &res, err
	}
	names, at := strings.Join(tc.tests, ", "), fmt.Sprintf("commit %s (%s)", short(tc.c.SHA), tc.c.Subject)
	if n.unproven(res, out) {
		return fmt.Sprintf("%s adds %s but they could not be replayed: the replay runs only the added tests, never a whole suite, and no run showed them. Check in the diff that they fail without the change",
			at, names), nil, nil
	}
	switch res.Name {
	case model.EventCheckPass:
		return fmt.Sprintf("test %s added in %s already passes at that commit: it passed before the change. If it only protects existing behaviour, remove the covers marker (it is then an ordinary test); if it asserts new behaviour, it must fail first: write the test, run it red, commit it alone, then the production code",
			names, at), nil, nil
	case model.EventCheckFail:
		if redAtCommit(res, tc.tests) {
			return "", nil, nil
		}
		out := lastCommandOutput(res.LogTail)
		if missingProdCode(out, n.files) { // the package under test does not exist yet: the right red
			return "", nil, nil
		}
		if !isTestRun(failed) && !testOutput.MatchString(out) && !pytestBroken.MatchString(out) && !pytestNoPytest.MatchString(out) {
			return fmt.Sprintf("%s adds %s but its L0 command `%s` failed, which is not a test failure (lint, build or another check): %s. Fix that in the commit; the red check of this commit could not be judged",
				at, names, commandText(failed), failureLocations(out)), nil, nil
		}
		return fmt.Sprintf("%s adds %s but they do not fail for the right reason: the commit must fail on an added test's assertion or on a symbol the production code does not have yet",
			at, names), nil, nil
	}
	return "", &res, nil // infra: the environment, not the history
}

func testPaths(c integrate.Commit) []string {
	var ps []string
	for _, f := range c.Files {
		if IsTestFile(f.Path) {
			ps = append(ps, f.Path)
		}
	}
	return ps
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

// RedGreenWarning marks, in a passing check's note, a finding of the red-green proof (D-300).
const RedGreenWarning = model.RedGreenWarning
