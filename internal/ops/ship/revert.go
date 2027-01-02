package ship

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// revertMissing stands for a file absent from a revision.
const revertMissing = "MISSING"

// revertPhase refuses a branch that puts a file back to how it was before one of
// the last 15 first-parent commits of BASE (after the 319 squash silently undid
// 318 and 320). SHIP_ALLOW_REVERT turns the refusal into a warning.
func (s *Ship) revertPhase(ctx context.Context, in GateInput) int {
	for _, b := range in.Branches {
		if !s.reverts(ctx, in.Base, b) {
			continue
		}
		if s.AllowRevert {
			s.say("SHIP_ALLOW_REVERT=1: continuing despite reverts in %s", b.Name)
			continue
		}
		s.say("revert gate failed for %s", b.Name)
		return ExitGate
	}
	return ExitOK
}

func (s *Ship) blob(ctx context.Context, rev, file string) string {
	out, err := s.Git.Run(ctx, "rev-parse", "-q", "--verify", rev+":"+file)
	if err != nil {
		return revertMissing
	}
	return strings.TrimSpace(out)
}

// reverts reports (and prints) every file b sets back to its content before a
// recent commit M of base: the blob equals the one at M^1, differs from the one
// at M and from the one at the merge base. A file whose content only moved
// elsewhere in the branch is not set back (D-739).
func (s *Ship) reverts(ctx context.Context, base string, b Branch) bool {
	ms, _ := s.Git.Run(ctx, "rev-list", "--first-parent", "--max-count=15", base)
	changed, _ := s.Git.Run(ctx, "diff", "--name-only", b.MergeBase, b.Name)
	var taken map[string]*change // read only once a file looks reverted
	found := false
	for _, f := range lines(changed) {
		bb := s.blob(ctx, b.Name, f)
		if bb == s.blob(ctx, b.MergeBase, f) {
			continue
		}
		for _, m := range lines(ms) {
			if _, err := s.Git.Run(ctx, "rev-parse", "-q", "--verify", m+"^1"); err != nil {
				continue
			}
			pb, mm := s.blob(ctx, m+"^1", f), s.blob(ctx, m, f)
			if pb == mm || bb != pb {
				continue
			}
			if taken == nil {
				taken = s.changes(ctx, b)
			}
			c := taken[f]
			if c.onlyMoved() {
				break // the content is still in the branch (D-739)
			}
			subj, _ := s.Git.Run(ctx, "log", "-1", "--format=%h %s", m)
			s.say("branch %s reverts %s on %s; rebase onto %s or justify (SHIP_ALLOW_REVERT=1 to override)", b.Name, strings.TrimSpace(subj), f, s.Dev)
			s.sayGone(c)
			found = true
			break
		}
	}
	return found
}

// change is what a branch did to one file, leaving out scaffolding: how many of
// the lines it took out git found elsewhere in the branch, which ones it did
// not, and which lines it put in.
type change struct {
	moved          int
	lost, restored []string
}

// onlyMoved reports that the file gave up content to other places and nothing
// else happened to it. A nil change (a binary file, an unreadable name) is not.
func (c *change) onlyMoved() bool {
	return c != nil && c.moved > 0 && len(c.lost) == 0 && len(c.restored) == 0
}

// sayGone lists what is really gone from a file that was partly moved. A plain
// revert moved nothing and keeps its one-line report.
func (s *Ship) sayGone(c *change) {
	if c == nil || c.moved == 0 {
		return
	}
	const most = 10
	for _, g := range []struct {
		label string
		lines []string
	}{{"lost", c.lost}, {"restored", c.restored}} {
		for i, l := range g.lines {
			if i == most {
				s.say("  %s: %d more lines", g.label, len(g.lines)-most)
				break
			}
			s.say("  %s: %s", g.label, l)
		}
	}
}

// The colors that tell git's moved lines from the others in changes. Git's own
// block detection decides what moved: only a run of at least 20 alphanumeric
// characters that the branch removes in one place and adds in another, so a
// closing brace or "return nil" found elsewhere proves nothing.
const (
	colorRemoved = "\x1b[31m"
	colorAdded   = "\x1b[32m"
	colorMovedIn = "\x1b[36m"
	colorMoved   = "\x1b[35m"
)

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// changes reads the branch's diff per file, with moved lines marked by git.
func (s *Ship) changes(ctx context.Context, b Branch) map[string]*change {
	var args []string
	for _, c := range []string{
		"core.quotePath=false",
		"color.diff.old=red", "color.diff.new=green",
		"color.diff.oldMoved=magenta", "color.diff.oldMovedAlternative=magenta",
		"color.diff.newMoved=cyan", "color.diff.newMovedAlternative=cyan",
		"color.diff.meta=normal", "color.diff.frag=normal", "color.diff.func=normal", "color.diff.context=normal",
	} {
		args = append(args, "-c", c)
	}
	// The options ops.SeeAll adds to a plain diff are spelled out, as it does
	// not look past the -c flags.
	args = append(args, "diff", "--ignore-submodules=none", "--no-ext-diff", "--no-textconv", "--no-renames",
		"--color=always", "--color-moved=blocks", "--color-moved-ws=ignore-all-space",
		"--ws-error-highlight=none", "--src-prefix=a/", "--dst-prefix=b/", b.MergeBase, b.Name)
	out, err := s.Git.Run(ctx, args...)
	files := map[string]*change{}
	if err != nil {
		return files // nothing is known to have moved: the refusal stands
	}
	var file string
	var c *change
	for _, l := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(ansi.ReplaceAllString(l, ""), "diff --git a/"); ok {
			file, c = rest[:max(0, (len(rest)-len(" b/"))/2)], &change{}
			files[file] = c
			continue
		}
		i := slices.IndexFunc([]string{colorRemoved, colorMoved, colorAdded, colorMovedIn}, func(p string) bool { return strings.HasPrefix(l, p) })
		if i < 0 || c == nil {
			continue
		}
		text := strings.TrimSpace(ansi.ReplaceAllString(l, "")[1:])
		if scaffold(file, text) {
			continue
		}
		switch i {
		case 0:
			c.lost = append(c.lost, text)
		case 1:
			c.moved++
		default:
			c.restored = append(c.restored, text)
		}
	}
	return files
}

// goImport matches one line of a Go import block; a blank ("_") import is left
// out, as dropping it changes behaviour.
var goImport = regexp.MustCompile(`^(\.|[A-Za-z]\w*)?\s*"[\w./~-]+"$`)

// scaffold reports a line whose loss says nothing: no letter or digit, or in Go
// a package clause or import, which the compiler checks and a move rewrites.
func scaffold(file, line string) bool {
	if !strings.ContainsFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return true
	}
	if !strings.HasSuffix(file, ".go") {
		return false
	}
	if strings.HasPrefix(line, "package ") || strings.HasPrefix(line, "import ") {
		return true
	}
	m := goImport.FindStringSubmatch(line)
	return m != nil && m[1] != "return"
}
