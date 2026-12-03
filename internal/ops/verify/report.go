package verify

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/ops"
)

const (
	maxLines    = 20  // standard output budget, summary line included
	maxLineLen  = 160 // characters per output line
	minStepRows = 1
)

type summary struct {
	results []result
	plan    Plan
	took    time.Duration
	tree    string
	log     string
	pass    bool
}

func formatLog(x result) string {
	status := "ok"
	switch {
	case x.skip != "":
		status = "skipped: " + x.skip
	case !x.ok:
		status = "FAILED"
	}
	return fmt.Sprintf("== %s (%s, %s) ==\n%s\n", x.name, status, x.took.Round(time.Millisecond), strings.TrimRight(x.out, "\n"))
}

var relevant = regexp.MustCompile(`^(--- FAIL|FAIL\b|panic:|# |\S+:\d+)|\bFAIL\b|[Ee]rror`)

// pick returns up to n of the lines most worth showing: the lines naming a
// failure first, else the first lines.
func pick(out string, n int) []string {
	var all, hit []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if len(l) > maxLineLen {
			l = l[:maxLineLen-3] + "..."
		}
		all = append(all, l)
		if relevant.MatchString(l) {
			hit = append(hit, l)
		}
	}
	if len(hit) > 0 {
		all = hit
	}
	if len(all) > n {
		all = all[:n]
	}
	return all
}

func writeSummary(w io.Writer, s summary) {
	tree := s.tree
	if len(tree) > 7 {
		tree = tree[:7]
	}
	var failed []string
	for _, x := range s.results {
		if !x.ok {
			failed = append(failed, x.name)
		}
	}
	pkgs := fmt.Sprintf("%d packages tested (%d changed, %d dependents)", len(s.plan.TestArgs), len(s.plan.Changed), len(s.plan.Dependents))
	if s.pass {
		fmt.Fprintf(w, "PASS verify: %s, %s, tree %s, log %s\n", pkgs, s.took.Round(time.Second), tree, s.log)
		return
	}
	fmt.Fprintf(w, "FAIL verify: %s failed; %s, %s, tree %s, log %s\n", strings.Join(failed, ", "), pkgs, s.took.Round(time.Second), tree, s.log)
	if len(failed) == 0 {
		return
	}
	per := (maxLines-1)/len(failed) - 1
	if per < minStepRows {
		per = minStepRows
	}
	for _, x := range s.results {
		if x.ok {
			continue
		}
		fmt.Fprintf(w, "- %s:\n", x.name)
		for _, l := range pick(x.out, per) {
			fmt.Fprintf(w, "    %s\n", l)
		}
	}
}

func printPlan(w io.Writer, cfg ops.Config, p Plan) {
	fmt.Fprintf(w, "verify plan (base %s)\n", cfg.Base)
	fmt.Fprintf(w, "changed packages: %s\n", strings.Join(p.Changed, " "))
	fmt.Fprintf(w, "dependents: %s\n", strings.Join(p.Dependents, " "))
	fmt.Fprintf(w, "suites: %s\n", strings.Join(p.Suites, " "))
	fmt.Fprintf(w, "go test (GOMAXPROCS=%d): %s\n", cfg.Verify.GoMaxProcs, strings.Join(p.TestArgs, " "))
	fmt.Fprintf(w, "go vet: %s\n", strings.Join(p.VetArgs, " "))
	for _, s := range cfg.Verify.Steps {
		fmt.Fprintf(w, "step %s: %s\n", s.Name, strings.Join(s.Run, " "))
	}
}
