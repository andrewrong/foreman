package blueprint

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
)

// Which failures are foreman's own and when a new release may try again (D-368).

// SameInfraLimit is how many infra events in a row with the same error make it
// foreman's fault: as many as handler errors in a row make one infra event, and
// one less than the infra cap needs for errors that differ.
const SameInfraLimit = 3

// foremanFault reports whether a hand-off by this event is foreman's own
// failure rather than the requirement's or something a human must do. A check
// failure whose signature another requirement's hand-off already carries is
// foreman's too: the same failure on unrelated requirements is the machine's,
// not the code's (D-382).
func foremanFault(ev Event) bool {
	if ev.Name == "check_fail" && ev.SharedWith != "" {
		return true
	}
	return slices.Contains([]string{"infra", "silent", "foreman_defect", "unexpected"}, ev.Name)
}

// Who a hand-off is for (D-454): the dev window for foreman's own faults, the
// project's requirement window when the requirement's acceptance is at fault,
// the owner for the rest.
const (
	ClassForeman     = "foreman"
	ClassRequirement = "requirement"
	ClassOwner       = "owner"
)

// handoffClass classifies the hand-off ev causes from signals the machine
// already has; whatever it does not recognise goes to the owner.
func handoffClass(ev Event) string {
	switch {
	case foremanFault(ev), ev.Mechanical, ev.BaseRed:
		return ClassForeman
	}
	switch ev.Name {
	case "bad_result", "coder_env_blocked", "ci_progress", "base_moved":
		return ClassForeman
	case "check_fail", "spec_conflict":
		return ClassRequirement
	}
	return ClassOwner
}

// Revisable is whether m is a bundle that takes its remaining parts again under
// the same req_id (D-593 5, D-713): handed back on the requirement, or handed
// off because the part's review used up its repair rounds. A hand-off stored
// before HandoffEvent was recorded counts as the review's.
func (m Machine) Revisable() bool {
	if m.PartsTotal == 0 || m.State != HandedOff {
		return false
	}
	review := m.HandoffClass == ClassOwner && m.HandoffFrom == Reviewing && m.RepairRounds >= RepairCap &&
		(m.HandoffEvent == "" || m.HandoffEvent == "review_changes")
	return m.HandoffClass == ClassRequirement || review
}

var runSpecific = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F-]{27}\b|\b[0-9a-fA-F]{7,40}\b|[0-9]+`)

// errorKey identifies an error text without what differs from run to run
// (ids, hashes, numbers, spacing); no text, no key.
func errorKey(detail string) string {
	text := strings.Join(strings.Fields(runSpecific.ReplaceAllString(detail, "#")), " ")
	if text == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// sameInfra is how many infra events in a row, ev included, carry ev's error.
func sameInfra(m Machine, ev Event) int {
	if key := errorKey(ev.Detail); key != "" && key == m.InfraKey {
		return m.InfraSame + 1
	}
	return 1
}

// resumable reports whether this release may resume a fault hand-off by itself:
// another release than the one that failed, and one that has not tried yet.
func resumable(m Machine, ev Event) bool {
	return m.Fault != "" && ev.Release != "" && ev.Release != m.FaultRelease && !slices.Contains(m.ResumedReleases, ev.Release)
}
