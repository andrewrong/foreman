package integrate

import (
	"context"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// PRBodyKey is the commit trailer a coder writes to put one line into the
// pull request body (D-137 1).
const PRBodyKey = "PR-Body"

// maxPRBodyLine bounds one carried line; a longer value is cut.
const maxPRBodyLine = 500

// PRBodyLines returns the PR-Body trailer values of the requirement's commits
// (those on foreman/<req id> that are not on the default branch), oldest
// first. git parses the trailers.
func (d *Dir) PRBodyLines(ctx context.Context, reqID string) ([]string, error) {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return nil, err
	}
	return d.trailerLines(ctx, d.mirrorBase()+"..refs/heads/"+branch, PRBodyKey)
}

// TrailerLines is trailerLines for other stages: the values of the trailers named
// key on the commits of rng (a revision range), oldest commit first.
func (d *Dir) TrailerLines(ctx context.Context, rng, key string) ([]string, error) {
	return d.trailerLines(ctx, rng, key)
}

// trailerLines lists the single-line values of the trailers named key on the
// commits of rng, oldest commit first.
func (d *Dir) trailerLines(ctx context.Context, rng, key string) ([]string, error) {
	out, err := d.r.Run(ctx, d.Path, "log", "--reverse", "--format=%(trailers:key="+key+",valueonly,separator=%x1e)%x1d", rng, "--")
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, rec := range strings.Split(out, "\x1d") {
		for _, v := range strings.Split(rec, "\x1e") {
			v = strings.Join(strings.Fields(v), " ") // a folded value becomes one line
			if v == "" {
				continue
			}
			if r := []rune(v); len(r) > maxPRBodyLine {
				v = string(r[:maxPRBodyLine])
			}
			lines = append(lines, v)
		}
	}
	return lines, nil
}
