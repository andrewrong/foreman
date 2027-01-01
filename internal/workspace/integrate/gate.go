package integrate

import (
	"context"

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
