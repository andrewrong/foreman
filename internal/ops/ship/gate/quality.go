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

	"github.com/andrewrong/foreman/internal/ops/ship"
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
	g.verdict("deadcode", err, in.Skip["deadcode"] || g.DeadcodeBin == "")
	g.verdict("advisor", aerr, in.Skip["advisor"] || g.Advisor == nil)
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
	tmp, err := os.MkdirTemp(g.tmpRoot(), "deadgate.")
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
