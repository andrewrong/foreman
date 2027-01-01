package leaks

import (
	"slices"

	"github.com/andrewrong/privguard"
	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/faillog"
)

// A reason in .privguard/allow.yaml is what privguard lets a mark count for
// once it is in the base commit. One that a change adds would let a session
// prepare its own approval, so it is asked about like a new mark (D-723).

// MarkRule is the one thing said about marks to whoever wrote a refused change.
const MarkRule = "Remove the value; do not mark it. A new gitleaks:allow or privguard:allow mark, or a reason newly added to " + allowFile + ", counts only after the owner has approved it, and a mark never lets through a private key, a curl credential, a Kubernetes secret or anything else found over several lines. " +
	"If a test needs the value, build the fake value at run time (assemble or generate it in the test), so that no scanner finds it in any file or commit."

// Report is r.Report with MarkRule in place of what privguard says about marks.
func Report(r *privguard.Refusal, what string) string {
	return faillog.WithoutMarkAdvice(r.Report(what)) + "\n" + MarkRule
}

// allowFile is where a project registers its reasons.
const allowFile = ".privguard/allow.yaml"

// reasonKind is the kind of a finding that is a newly registered reason.
const reasonKind = "allow-reason"

// newReasons are the reasons registered at head and not at trusted. One whose
// line cannot be told has line 0, which nobody can approve.
func newReasons(git func(args ...string) (string, error), head, trusted string) ([]privguard.Finding, error) {
	now, body, err := reasonsIn(git, head)
	if err != nil || len(now) == 0 {
		return nil, err
	}
	old, _, err := reasonsIn(git, trusted)
	if err != nil {
		return nil, err
	}
	lines := reasonsAt(body)
	var out []privguard.Finding
	for _, id := range now {
		if slices.Contains(old, id) {
			continue
		}
		f := privguard.Finding{Rule: "mark", Kind: reasonKind, File: allowFile + "@" + head[:8]}
		for line, ids := range lines {
			if slices.Contains(ids, id) {
				f.Line = line
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// reasonsIn are the reasons privguard reads at rev, and the file. A file it
// cannot read registers none.
func reasonsIn(git func(args ...string) (string, error), rev string) (ids []string, body string, err error) {
	have, err := git("ls-tree", "--name-only", rev, "--", allowFile)
	if err != nil || have == "" {
		return nil, "", err
	}
	if body, err = git("cat-file", "-p", rev+":"+allowFile); err != nil {
		return nil, "", err
	}
	ids, err = privguard.ParseAllowReasons([]byte(body))
	if err != nil {
		return nil, body, nil
	}
	return ids, body, nil
}

// reasonsAt are the reasons of an allow.yaml by the line their id is on.
func reasonsAt(body string) map[int][]string {
	var f struct {
		Reasons []struct {
			ID yaml.Node `yaml:"id"`
		} `yaml:"reasons"`
	}
	out := map[int][]string{}
	if yaml.Unmarshal([]byte(body), &f) != nil {
		return out
	}
	for _, r := range f.Reasons {
		id := r.ID.Value
		if r.ID.Alias != nil {
			id = r.ID.Alias.Value
		}
		out[r.ID.Line] = append(out[r.ID.Line], id)
	}
	return out
}
