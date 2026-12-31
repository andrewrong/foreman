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

// GateLists stops a gate whose word lists are not there (leaks.CheckLists).
func GateLists(gate privguard.PushGate, project string) error {
	return leaks.CheckLists(gate, project)
}
