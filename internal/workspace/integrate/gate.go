package integrate

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// GateStops are the refusals of the privacy gate that no setting turns off
// (D-708) in the commits of base..head GitHub does not have yet: what is
// neither on defaultRef ("" when unknown) nor on a published requirement
// branch. See leaks.Commits.
func GateStops(ctx context.Context, gate privguard.PushGate, identities []string, dir, base, head, defaultRef string) ([]privguard.Finding, error) {
	revs := []string{head, "^" + base}
	if defaultRef != "" {
		revs = append(revs, "^"+defaultRef)
	}
	return leaks.Commits(ctx, gate, identities, dir, append(revs, "--not", "--glob="+remoteRefPrefix+"*")...)
}

// GateListWarnings counts the lines of gate's word lists that probably match
// nothing (leaks.ListWarnings).
func GateListWarnings(gate privguard.PushGate) int {
	n := 0
	for _, path := range []string{gate.TermsPath, gate.ProjectTermsPath} {
		warnings, _ := leaks.ListWarnings(path) // a list that cannot be read stops the gate itself
		n += len(warnings)
	}
	return n
}

// GateWhole is leaks.Whole, the stops before a merge (D-740).
func GateWhole(ctx context.Context, gate privguard.PushGate, dir, base, head string) ([]privguard.Finding, error) {
	return leaks.Whole(ctx, gate, dir, base, head)
}

// GateLists stops a gate whose word lists are not there (leaks.CheckLists).
func GateLists(gate privguard.PushGate, project string) error {
	return leaks.CheckLists(gate, project)
}

// The allow marks a change adds and what the owner let through (leaks, D-709).
type (
	MarkStore     = leaks.MarkStore
	MarkedRefusal = leaks.MarkedRefusal
)

// GateMarked is leaks.Marked.
func GateMarked(ctx context.Context, gate privguard.PushGate, dir, base, head, trusted string, pushed []privguard.Finding) (found, strict []privguard.Finding, shown func(string) string, err error) {
	return leaks.Marked(ctx, gate, dir, base, head, trusted, pushed)
}

// SessionCheck is leaks.SessionCheck, the gate of a coder's own run.
func SessionCheck(ctx context.Context, gate privguard.PushGate, dir, base, head string) error {
	return leaks.SessionCheck(ctx, gate, dir, base, head)
}

// RefusalReport is leaks.Report, the refusal as the coder reads it.
func RefusalReport(r *privguard.Refusal, what string) string { return leaks.Report(r, what) }

// GateField and GateWhere are leaks.Field and leaks.Where, for the merge step
// (MD-12).
func GateField(c privguard.Checker, req, field string) privguard.Checker {
	return leaks.Field(c, req, field)
}

func GateWhere(r *privguard.Refusal) string { return leaks.Where(r.Findings) }

// GateReport names findings by file, line and kind, short enough that a message
// to the owner keeps them.
func GateReport(r *privguard.Refusal) string {
	var out []string
	for i, f := range r.Findings {
		if i == 5 {
			out = append(out, fmt.Sprintf("另有 %d 处", len(r.Findings)-i))
			break
		}
		out = append(out, fmt.Sprintf("%s:%d %s", f.File, f.Line, f.Kind))
	}
	return strings.Join(out, "；")
}
