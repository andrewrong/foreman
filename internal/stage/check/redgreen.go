package check

import (
	"context"
	"fmt"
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
//   - every acceptance item has a test with a "covers: A<n>" marker;
//   - the final head is green (the L0 and acceptance run the check stage does).

// CoverItem is one acceptance item of the PR body table.
type CoverItem struct{ ID, Text string }

// commitTests are the new tests (names) a commit adds to its test files.
func commitTests(ctx context.Context, integ *integrate.Dir, c integrate.Commit) ([]string, error) {
	var added []string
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
				added = append(added, t.Name)
			}
		}
	}
	return added, nil
}

// headTests are the tests of every test file of head by the items they cover.
func headTests(ctx context.Context, integ *integrate.Dir, head string) (map[string][]string, error) {
	files, err := integ.FilesAt(ctx, head)
	if err != nil {
		return nil, err
	}
	by := map[string][]string{}
	for _, f := range files {
		if !IsTestFile(f) {
			continue
		}
		src, ok, err := integ.FileAt(ctx, head, f)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, t := range scanTests(f, src) {
			for _, id := range t.Covers {
				if !slices.Contains(by[id], t.Name) {
					by[id] = append(by[id], t.Name)
				}
			}
		}
	}
	return by, nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// redGreen is the gate's verdict over base..head. A rejection is a check_fail
// whose detail says what to change; bad is false when the history is sound.
func redGreen(ctx context.Context, env Env, r Request, head, base string) (ev model.Event, bad bool, err error) {
	commits, err := env.Integ.CommitsBetween(ctx, base, head)
	if err != nil {
		return ev, false, fmt.Errorf("red-green: commits: %w", err)
	}
	covered, err := headTests(ctx, env.Integ, head)
	if err != nil {
		return ev, false, fmt.Errorf("red-green: tests at head: %w", err)
	}
	var findings []string
	for _, id := range r.RedGreen {
		if len(covered[id]) == 0 {
			findings = append(findings, fmt.Sprintf("acceptance %s has no test: add a test that asserts it and put a marker comment `covers: %s` in it (`// covers: %s` in Go, `# covers: %s` in Python)", id, id, id, id))
		}
	}
	type testCommit struct {
		c     integrate.Commit
		tests []string
	}
	var testCommits []testCommit
	for _, c := range commits {
		if c.Squash { // the program's own squash of an earlier, judged round
			continue
		}
		tests, err := commitTests(ctx, env.Integ, c)
		if err != nil {
			return ev, false, fmt.Errorf("red-green: tests of %s: %w", short(c.SHA), err)
		}
		if len(tests) == 0 {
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
				short(c.SHA), c.Subject, strings.Join(tests, ", "), strings.Join(other, ", ")))
			continue
		}
		testCommits = append(testCommits, testCommit{c, tests})
	}
	if len(findings) > 0 {
		return rejectGate(head, findings, ""), true, nil
	}
	for _, tc := range testCommits {
		j := l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: tc.c.SHA, Base: base, Commands: r.Commands, FullOn: r.FullOn,
			Profiles: r.Profiles, Override: r.Override, Nice: true}
		res, err := runL0(ctx, env, j)
		if err != nil {
			return res, true, err
		}
		switch res.Name {
		case model.EventCheckPass:
			return rejectGate(head, []string{fmt.Sprintf("test %s added in commit %s (%s) already passes at that commit: a test proves nothing until it is seen failing for the right reason. Write the test first, run it red, commit it alone, then the production code",
				strings.Join(tc.tests, ", "), short(tc.c.SHA), tc.c.Subject)}, ""), true, nil
		case model.EventCheckFail:
			if !redAtCommit(res, tc.tests) {
				return rejectGate(head, []string{fmt.Sprintf("commit %s (%s) adds %s but they do not fail for the right reason: the commit must fail on an added test's assertion or on a symbol the production code does not have yet",
					short(tc.c.SHA), tc.c.Subject, strings.Join(tc.tests, ", "))}, res.LogTail), true, nil
			}
		default:
			return res, true, nil // infra: the environment, not the history
		}
	}
	return ev, false, nil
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

// CoverageTable is the PR body table "验收条目 → 测试 → 先红提交 → 最终绿" of the
// session history base..head, built from the same git data the gate walks.
func CoverageTable(ctx context.Context, integ *integrate.Dir, base, head string, items []CoverItem) (string, error) {
	commits, err := integ.CommitsBetween(ctx, base, head)
	if err != nil {
		return "", err
	}
	first := map[string]string{} // test name -> the commit that added it
	for _, c := range commits {
		tests, err := commitTests(ctx, integ, c)
		if err != nil {
			return "", err
		}
		for _, t := range tests {
			if _, ok := first[t]; !ok {
				first[t] = short(c.SHA)
			}
		}
	}
	covered, err := headTests(ctx, integ, head)
	if err != nil {
		return "", err
	}
	cell := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ") }
	var b strings.Builder
	b.WriteString("| 验收条目 | 内容 | 测试 | 先红提交 | 最终绿 |\n| --- | --- | --- | --- | --- |\n")
	for _, it := range items {
		tests := covered[it.ID]
		sort.Strings(tests)
		var commits []string
		for _, t := range tests {
			commits = append(commits, first[t])
		}
		verdict := "✅"
		if len(tests) == 0 {
			verdict = "❌ 无测试"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", it.ID, cell(it.Text), cell(strings.Join(tests, ", ")), strings.Join(commits, ", "), verdict)
	}
	return b.String(), nil
}
