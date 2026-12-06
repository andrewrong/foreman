package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops/ship"
)

const (
	defaultBatchBytes = 48000 // diff bytes per advisor call (the prompt goes over stdin)
	advisorTimeout    = 5 * time.Minute
)

const advisorPrompt = `Review this Go branch diff for the foreman project (Go, spec-driven, small deep modules). Look for:
1. garbage or duplicated code (copy-paste, dead branches, leftover debug);
2. unnecessary abstraction or framework (an interface/wrapper/option struct with one use);
3. code superseded by this change but not deleted;
4. tests that break the rules: only asserting a mock was called, grepping source or text, asserting a constant equals itself, time.Sleep or the real clock.
Only report real problems visible in the diff; do not nitpick style. The branch diff is split into batches by file; this is one batch, and a file larger than a batch is split into numbered parts. Judge only what you see here.
Report each problem on its own line, exactly as: FINDING {"file":"<path>","symbol":"<function, type or test name the finding is about>","line":<n>,"rule":"<1-4>","reason":"<one sentence, Chinese>"}
Cite only a file and symbol that appear in the diff below; a finding whose file or symbol does not exist is discarded mechanically.
The LAST line of your reply must be exactly ` + "`VERDICT: PASS` or `VERDICT: BLOCK`" + ` (BLOCK only for a concrete problem from items 1-4, backed by a FINDING).

`

// finding is one structured problem the model reports.
type finding struct {
	File   string `json:"file"`
	Symbol string `json:"symbol"`
	Line   int    `json:"line"`
	Rule   string `json:"rule"`
	Reason string `json:"reason"`
}

func (f finding) String() string {
	s := f.File
	if f.Line > 0 {
		s += fmt.Sprintf(":%d", f.Line)
	}
	if f.Symbol != "" {
		s += " " + f.Symbol
	}
	return fmt.Sprintf("%s [rule %s]: %s", s, f.Rule, f.Reason)
}

// pieces returns the diff of every changed file of the branch, non-test files
// first. The generated spec/tests.yaml is the only file left out. A diff larger
// than limit is cut by lines into numbered parts, never dropped.
func (g *Gate) pieces(ctx context.Context, b ship.Branch, limit int) ([]string, error) {
	rng := b.MergeBase + ".." + b.Name
	names, err := g.git(ctx, "diff", "--name-only", "-z", "--no-renames", rng)
	if err != nil {
		return nil, fmt.Errorf("git diff --name-only: %w", err)
	}
	var files []string
	for _, f := range strings.Split(names, "\x00") {
		if f = strings.TrimSpace(f); f != "" && f != "spec/tests.yaml" {
			files = append(files, f)
		}
	}
	isTest := func(f string) bool { return strings.HasSuffix(f, "_test.go") }
	sort.SliceStable(files, func(i, j int) bool { return !isTest(files[i]) && isTest(files[j]) })
	var out []string
	for _, f := range files {
		d, err := g.git(ctx, "diff", "-U2", "--no-renames", rng, "--", f)
		if err != nil {
			return nil, fmt.Errorf("git diff %s: %w", f, err)
		}
		out = append(out, split(f, d, limit)...)
	}
	return out, nil
}

// split cuts a file diff into parts of at most limit bytes on line boundaries.
func split(file, diff string, limit int) []string {
	if len(diff) <= limit {
		return []string{diff}
	}
	var parts []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			parts = append(parts, cur.String())
			cur.Reset()
		}
	}
	room := limit - len(file) - 40 // the part label
	for _, l := range strings.SplitAfter(diff, "\n") {
		for len(l) > room { // a single very long line
			flush()
			parts = append(parts, l[:room])
			l = l[room:]
		}
		if cur.Len()+len(l) > room {
			flush()
		}
		cur.WriteString(l)
	}
	flush()
	for i, p := range parts {
		parts[i] = fmt.Sprintf("[%s part %d/%d]\n%s", file, i+1, len(parts), p)
	}
	return parts
}

// batches packs pieces in order into groups of at most limit bytes.
func batches(ps []string, limit int) []string {
	var out []string
	var cur strings.Builder
	for _, p := range ps {
		if cur.Len() > 0 && cur.Len()+len(p) > limit {
			out = append(out, cur.String())
			cur.Reset()
		}
		cur.WriteString(p)
		if !strings.HasSuffix(p, "\n") {
			cur.WriteString("\n")
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// verified reports whether the finding names a file of the branch and, when it
// names a symbol, that symbol occurs in the file or somewhere in the branch.
func (g *Gate) verified(ctx context.Context, b ship.Branch, f finding) bool {
	if strings.TrimSpace(f.File) == "" || strings.HasPrefix(f.File, "-") {
		return false
	}
	content, err := g.git(ctx, "show", b.Name+":"+f.File)
	if err != nil {
		return false
	}
	if f.Symbol == "" || strings.Contains(content, f.Symbol) {
		return true
	}
	_, err = g.git(ctx, "grep", "-qF", "-e", f.Symbol, b.Name)
	return err == nil
}

// parseFindings returns the structured findings of a reply; a FINDING line that
// is not valid JSON comes back as a raw line in bad.
func parseFindings(text string) (fs []finding, bad []string) {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-*• "))
		rest, ok := strings.CutPrefix(l, "FINDING")
		if !ok {
			continue
		}
		var f finding
		if err := json.Unmarshal([]byte(strings.TrimSpace(rest)), &f); err != nil {
			bad = append(bad, l)
			continue
		}
		fs = append(fs, f)
	}
	return fs, bad
}

// review sends the whole diff of one branch in batches and combines the
// verdicts. It returns the verified findings of batches that said BLOCK and the
// reasons the review is incomplete (a batch failed or had no verdict).
func (g *Gate) review(ctx context.Context, b ship.Branch) (blocking []finding, incomplete []string) {
	limit := g.AdvisorBatchBytes
	if limit <= 0 {
		limit = defaultBatchBytes
	}
	ps, err := g.pieces(ctx, b, limit)
	if err != nil {
		return nil, []string{err.Error()}
	}
	bs := batches(ps, limit)
	if len(bs) == 0 {
		return nil, []string{"no diff to review"}
	}
	log, _ := g.git(ctx, "log", "--no-merges", "--format=- %s", b.MergeBase+".."+b.Name)
	for i, body := range bs {
		prompt := fmt.Sprintf("%s## batch %d/%d\n## commits\n%s\n## diff\n%s", advisorPrompt, i+1, len(bs), strings.TrimSpace(log), body)
		cctx, cancel := context.WithTimeout(ctx, advisorTimeout) // real-clock: bounds one claude subprocess, which the fake clock cannot drive
		res, err := g.Advisor.Oneshot(cctx, claude.OneshotSpec{Model: g.AdvisorModel, Prompt: prompt})
		cancel()
		if err != nil {
			incomplete = append(incomplete, fmt.Sprintf("batch %d/%d failed: %v", i+1, len(bs), err))
			continue
		}
		v := verdict(res.Text)
		if v == "" {
			incomplete = append(incomplete, fmt.Sprintf("batch %d/%d gave no verdict", i+1, len(bs)))
			continue
		}
		fs, bad := parseFindings(res.Text)
		for _, l := range bad {
			g.say("dropped: unverifiable (%s) %s", b.Name, l)
		}
		for _, f := range fs {
			if !g.verified(ctx, b, f) {
				g.say("dropped: unverifiable (%s) %s", b.Name, f)
			} else if v == "BLOCK" {
				blocking = append(blocking, f)
			}
		}
	}
	return blocking, incomplete
}

// advise reviews each branch. Only verified findings block. A branch whose
// review could not be completed is INCOMPLETE (未完整评审): reported, never PASS,
// never blocking by itself.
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
		blocking, incomplete := g.review(ctx, b)
		if len(incomplete) > 0 {
			g.say("== advisor %s: VERDICT: INCOMPLETE 未完整评审 (%s) ==", b.Name, strings.Join(incomplete, "; "))
		}
		switch {
		case len(blocking) > 0:
			lines := []string{b.Name + ":"}
			for _, f := range blocking {
				lines = append(lines, "- "+f.String())
			}
			blocked = append(blocked, strings.Join(lines, "\n"))
		case len(incomplete) == 0:
			g.say("== advisor %s: VERDICT: PASS ==", b.Name)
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
