package shipci

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/privguard"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/forge/client"
)

const maxNames = 30 // of one job

var (
	// What this repository's budget gates (C-06, D-268) print for each offender.
	budgetRE    = regexp.MustCompile(`(?m)^\s+test(?:budget|slow)_test\.go:\d+: (\S+): ([\d.]+s > .*)$`)
	timeoutRE   = regexp.MustCompile(`(?m)^panic: test timed out after (\S+)\n(?:[ \t]*running tests:\n((?:\t\t.*\n)+))?`)
	runningRE   = regexp.MustCompile(`(?m)^\t\t(\S+) \(`)
	failedPkgRE = regexp.MustCompile(`(?m)^FAIL\t(\S+)`)
)

// FailedTests names what failed in each failed job of a run, one "job: name"
// entry per failing test, budget offender, test running at a package timeout or
// failed package (D-737). A job that names none says which step failed.
func (g CI) FailedTests(ctx context.Context, id int64) ([]string, error) {
	ctx = client.WithUse(ctx, free())
	jobs, err := g.jobs(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, j := range jobs {
		// A job over its time limit is not a "failure".
		if !slices.Contains([]string{"failure", "timed_out", "cancelled"}, j.GetConclusion()) {
			continue
		}
		var names []string
		if log, err := g.jobLog(ctx, j.GetID()); err != nil {
			names = []string{"log not fetched: " + strings.TrimSpace(err.Error())}
		} else if names = failedNames(log); len(names) == 0 {
			var steps []string
			for _, s := range j.Steps {
				if s.GetConclusion() == "failure" {
					steps = append(steps, s.GetName())
				}
			}
			names = []string{"no failing test named (failed step: " + strings.Join(steps, ", ") + ")"}
		}
		if more := len(names) - maxNames; more > 0 {
			names = append(names[:maxNames], fmt.Sprintf("and %d more", more))
		}
		for _, n := range names {
			out = append(out, privguard.Redact(j.GetName()+": "+n))
		}
	}
	return out, nil
}

// failedNames reads the names out of one job log.
func failedNames(log string) []string {
	lines := strings.Split(log, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(stampRE.ReplaceAllString(l, ""), "\r")
	}
	log = strings.Join(lines, "\n")
	names := faillog.FailingTests(log)
	for _, m := range budgetRE.FindAllStringSubmatch(log, -1) {
		names = append(names, m[1]+" over budget ("+m[2]+")")
	}
	for _, m := range timeoutRE.FindAllStringSubmatch(log, -1) {
		running := runningRE.FindAllStringSubmatch(m[2], -1)
		for _, r := range running {
			names = append(names, r[1]+" running at the "+m[1]+" timeout")
		}
		if len(running) == 0 {
			names = append(names, "a test binary timed out after "+m[1])
		}
	}
	for _, m := range failedPkgRE.FindAllStringSubmatch(log, -1) {
		if n := "package " + m[1]; !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}
