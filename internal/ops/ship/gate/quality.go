package gate

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops/ship"
)

const (
	advisorBudget  = 11800 // bytes of brief, under the 12 KB cap
	advisorTimeout = 5 * time.Minute
)

// quality runs the size report and the dead-code gate while the advisor review
// (network only) runs beside them; the report is always printed.
func (g *Gate) quality(ctx context.Context, in ship.GateInput) error {
	adv := make(chan error, 1)
	buf := &syncBuf{}
	ag := &Gate{Config: g.Config}
	ag.Out = buf
	go func() { adv <- ag.advise(ctx, in) }()
	_ = g.size(ctx, in)
	err := g.dead(ctx, in)
	aerr := <-adv
	g.say("%s", strings.TrimSpace(buf.String()))
	if err != nil {
		return err
	}
	return aerr
}

// size prints added and removed lines per branch and the C-03 counts of every
// touched package. It never blocks.
func (g *Gate) size(ctx context.Context, in ship.GateInput) error {
	g.say("== size report (never blocks) ==")
	for _, b := range in.Branches {
		out, _ := g.git(ctx, "diff", "--numstat", b.MergeBase+".."+b.Name)
		var na, nd, ta, td, oa, od int
		for _, l := range strings.Split(out, "\n") {
			f := strings.Fields(l)
			if len(f) != 3 {
				continue
			}
			a, e1 := strconv.Atoi(f[0])
			d, e2 := strconv.Atoi(f[1])
			if e1 != nil || e2 != nil {
				continue
			}
			switch {
			case strings.HasSuffix(f[2], "_test.go"):
				ta, td = ta+a, td+d
			case strings.HasSuffix(f[2], ".go"):
				na, nd = na+a, nd+d
			default:
				oa, od = oa+a, od+d
			}
		}
		g.say("%s: non-test go +%d -%d | test go +%d -%d | other files +%d -%d", b.Name, na, nd, ta, td, oa, od)
	}
	diff, _ := g.git(ctx, "diff", "--name-only", in.Base+"..HEAD", "--", "*.go")
	dirs := map[string]bool{}
	for _, f := range strings.Fields(diff) {
		dirs[path.Dir(f)] = true
	}
	var names []string
	for d := range dirs {
		names = append(names, d)
	}
	sort.Strings(names)
	for _, d := range names {
		g.packageSize(d)
	}
	return nil
}

var exceptionRe = regexp.MustCompile(`package: (\S+),\s+non_test_lines: (\d+), test_lines: (\d+)`)

func (g *Gate) packageSize(dir string) {
	ents, err := os.ReadDir(filepath.Join(g.Dir, dir))
	if err != nil {
		g.say("%s: removed", dir)
		return
	}
	var nt, t int
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(g.Dir, dir, e.Name()))
		n := bytes.Count(b, []byte("\n"))
		if strings.HasSuffix(e.Name(), "_test.go") {
			t += n
		} else {
			nt += n
		}
	}
	limNT, limT, note := 3000, 4500, ""
	if spec, err := os.ReadFile(filepath.Join(g.Dir, "spec/design/modules.yaml")); err == nil {
		for _, m := range exceptionRe.FindAllStringSubmatch(string(spec), -1) {
			if m[1] == dir {
				limNT, _ = strconv.Atoi(m[2])
				limT, _ = strconv.Atoi(m[3])
				note = " (owner exception)"
			}
		}
	}
	flag := ""
	switch {
	case nt > limNT || t > limT:
		flag = "  OVER LIMIT"
	case nt*100/limNT >= 90 || t*100/limT >= 90:
		flag = "  (>=90%)"
	}
	g.say("%-40s non-test %5d  test %5d  limit %d/%d%s%s", dir, nt, t, limNT, limT, note, flag)
}

var (
	lineNoRe = regexp.MustCompile(`^([^:]+):\d+:\d+: `)
	markerRe = regexp.MustCompile(`unreachable func: [A-Za-z0-9_.]*\bis[A-Z][A-Za-z0-9_]*$`)
)

// deadReport lists unreachable funcs of the tree at dir, without line numbers
// and without sealed-interface marker methods.
func (g *Gate) deadReport(ctx context.Context, dir string) map[string]bool {
	out, _ := g.sh(ctx, dir, nil, g.DeadcodeBin, "-test", "./...")
	set := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		if !strings.Contains(l, ": unreachable func: ") || markerRe.MatchString(l) {
			continue
		}
		set[lineNoRe.ReplaceAllString(l, "$1: ")] = true
	}
	return set
}

// dead blocks on unreachable funcs that the merge introduced (absent from the
// report of the base tree). Old ones are only counted.
func (g *Gate) dead(ctx context.Context, in ship.GateInput) error {
	if in.Skip["deadcode"] {
		g.say("dead-code gate skipped (--skip deadcode)")
		return nil
	}
	if g.DeadcodeBin == "" {
		g.say("WARN: no deadcode binary; dead-code gate skipped")
		return nil
	}
	tmp, err := os.MkdirTemp("", "deadgate.")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	wt := filepath.Join(tmp, "base")
	if out, err := g.git(ctx, "worktree", "add", "-q", "--detach", wt, in.Base); err != nil {
		g.say("WARN: cannot create base worktree, dead-code gate skipped: %v %s", err, out)
		return nil
	}
	base := g.deadReport(ctx, wt)
	_, _ = g.git(ctx, "worktree", "remove", "--force", wt)
	_, _ = g.git(ctx, "worktree", "prune")
	head := g.deadReport(ctx, g.Dir)
	var fresh []string
	old := 0
	for l := range head {
		if base[l] {
			old++
		} else {
			fresh = append(fresh, l)
		}
	}
	sort.Strings(fresh)
	g.say("== dead code (deadcode -test; base %.7s) ==\npre-existing (reported only): %d", in.Base, old)
	var blocked, excused []string
	for _, l := range fresh {
		if g.excused(ctx, in, l) {
			excused = append(excused, l)
		} else {
			blocked = append(blocked, l)
		}
	}
	if len(excused) > 0 {
		g.say("new unreachable funcs only in --no-deadcode branches:\n  skipped: %s", strings.Join(excused, "\n  skipped: "))
	}
	if len(blocked) == 0 {
		if len(excused) == 0 {
			g.say("no new unreachable funcs")
		}
		return nil
	}
	return fmt.Errorf("new unreachable funcs introduced by the merge (delete them, or wire them up; escape: --no-deadcode <branch> or --skip deadcode):\n  %s", strings.Join(blocked, "\n  "))
}

// excused reports whether a new unreachable func (a "file: unreachable func: X"
// line) is only in files that branches with --no-deadcode touched. A file no
// branch touched, or one a non-skipped branch also touched, is not excused.
func (g *Gate) excused(ctx context.Context, in ship.GateInput, line string) bool {
	file, _, _ := strings.Cut(line, ": ")
	touched := false
	for _, b := range in.Branches {
		out, _ := g.git(ctx, "diff", "--name-only", b.MergeBase+".."+b.Name, "--", file)
		if strings.TrimSpace(out) == "" {
			continue
		}
		if !b.NoDeadcode {
			return false
		}
		touched = true
	}
	return touched
}

const advisorPrompt = `Review this Go branch diff for the foreman project (Go, spec-driven, small deep modules). Look for:
1. garbage or duplicated code (copy-paste, dead branches, leftover debug);
2. unnecessary abstraction or framework (an interface/wrapper/option struct with one use);
3. code superseded by this change but not deleted;
4. tests that break the rules: only asserting a mock was called, grepping source or text, asserting a constant equals itself, time.Sleep or the real clock.
Only report real problems visible in the diff; do not nitpick style. Diff may be truncated (marked). Write findings in Chinese, one line each with file and reason, under 400 characters total.
The LAST line of your reply must be exactly ` + "`VERDICT: PASS` or `VERDICT: BLOCK`" + ` (BLOCK only for a concrete problem from items 1-4).

`

func clip(s string, n int) string {
	if n < 0 {
		n = 0
	}
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("\n[... truncated, %d bytes total]\n", len(s))
}

// brief builds the advisor input for one branch: commit subjects, diffstat, the
// non-test diff and then the test diff, within advisorBudget bytes.
func (g *Gate) brief(ctx context.Context, b ship.Branch) string {
	rng := b.MergeBase + ".." + b.Name
	log, _ := g.git(ctx, "log", "--no-merges", "--format=- %s", rng)
	stat, _ := g.git(ctx, "diff", "--stat=100", rng)
	var sb strings.Builder
	sb.WriteString(advisorPrompt)
	sb.WriteString("## commits\n" + clip(log, 1500) + "\n## diffstat\n" + clip(stat, 1800) + "\n## non-test diff\n")
	nt, _ := g.git(ctx, "diff", "-U2", rng, "--", ".", ":!*_test.go", ":!spec/decisions.yaml", ":!spec/tests.yaml", ":!*/testdata/*")
	t, _ := g.git(ctx, "diff", "-U2", rng, "--", "*_test.go")
	room := advisorBudget - sb.Len() - 60
	ntMax := room * 7 / 10
	if room-len(t) > ntMax {
		ntMax = room - len(t)
	}
	if ntMax > room {
		ntMax = room
	}
	sb.WriteString(clip(nt, ntMax))
	sb.WriteString("\n## test diff\n")
	if left := advisorBudget - sb.Len() - 80; left > 200 {
		sb.WriteString(clip(t, left))
	}
	return sb.String()
}

// advise sends each branch to the advisor. BLOCK fails; an infrastructure
// failure, a timeout or a reply without a verdict only warns.
func (g *Gate) advise(ctx context.Context, in ship.GateInput) error {
	if in.Skip["advisor"] {
		g.say("advisor skipped (--skip advisor)")
		return nil
	}
	if g.Advisor == nil {
		g.say("WARN: no advisor configured; review skipped")
		return nil
	}
	var blocked []string
	for _, b := range in.Branches {
		if b.NoAdvisor {
			g.say("advisor skipped (%s, --no-advisor)", b.Name)
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, advisorTimeout) // real-clock: bounds one claude subprocess, which the fake clock cannot drive
		res, err := g.Advisor.Oneshot(cctx, claude.OneshotSpec{Model: g.AdvisorModel, Prompt: g.brief(ctx, b)})
		cancel()
		if err != nil {
			g.say("WARN: advisor failed for %s (%v); continuing without review", b.Name, err)
			continue
		}
		switch verdict(res.Text) {
		case "PASS":
			g.say("== advisor %s: VERDICT: PASS ==", b.Name)
		case "BLOCK":
			blocked = append(blocked, b.Name+":\n"+strings.TrimSpace(res.Text))
		default:
			g.say("WARN: advisor gave no explicit verdict for %s; continuing", b.Name)
		}
	}
	if len(blocked) > 0 {
		return fmt.Errorf("advisor review blocked:\n%s", strings.Join(blocked, "\n"))
	}
	return nil
}

// verdict returns PASS or BLOCK from the last non-empty line, or "".
func verdict(text string) string {
	ls := strings.Split(strings.TrimSpace(text), "\n")
	last := strings.Map(func(r rune) rune {
		if r == ' ' || r == '*' || r == '`' || r == '\t' || r == '\r' {
			return -1
		}
		return r
	}, ls[len(ls)-1])
	switch last {
	case "VERDICT:PASS":
		return "PASS"
	case "VERDICT:BLOCK":
		return "BLOCK"
	}
	return ""
}
