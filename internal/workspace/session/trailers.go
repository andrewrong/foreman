package session

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// TrailerCommit is a commit with at least one trailer of the asked key.
type TrailerCommit struct {
	SHA    string
	At     time.Time // commit time
	Values []string  // the trailer values, in message order
}

// TrailerCommits lists the newest limit commits of refs/heads/<branch> in the
// mirror that carry a trailer named key (case-insensitive), newest first.
// git itself parses the trailers (the "Req: <id>" lines of D-124 ②).
func (m *Mirror) TrailerCommits(ctx context.Context, branch, key string, limit int) ([]TrailerCommit, error) {
	if err := git.ValidateName(branch); err != nil {
		return nil, err
	}
	if key == "" || strings.ContainsAny(key, ",=) \n") || limit <= 0 {
		return nil, fmt.Errorf("session: bad trailer query (key %q, limit %d)", key, limit)
	}
	format := "--format=%H%x1f%ct%x1f%(trailers:key=" + key + ",valueonly,separator=%x1e)%x1d"
	out, err := m.r.Run(ctx, m.Dir, "log", "-n", strconv.Itoa(limit), format, "--end-of-options", "refs/heads/"+branch)
	if err != nil {
		return nil, err
	}
	var commits []TrailerCommit
	for _, rec := range strings.Split(out, "\x1d") {
		rec = strings.TrimLeft(rec, "\n")
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("session: unexpected git log record")
		}
		sec, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("session: bad commit time in git log: %w", err)
		}
		var values []string
		for _, v := range strings.Split(parts[2], "\x1e") {
			if v = strings.TrimSpace(v); v != "" {
				values = append(values, v)
			}
		}
		if len(values) > 0 {
			commits = append(commits, TrailerCommit{SHA: parts[0], At: time.Unix(sec, 0).UTC(), Values: values})
		}
	}
	return commits, nil
}
