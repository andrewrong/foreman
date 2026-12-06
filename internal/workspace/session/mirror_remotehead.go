package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// RemoteHead is the tip of refs/heads/<branch> as the remote reports it right
// now (ls-remote, authenticated like a fetch). The mirror's own refs are not
// consulted, so a push the mirror has not fetched yet shows (D-318). A branch
// the remote lacks is an error.
func (m *Mirror) RemoteHead(ctx context.Context, branch string) (string, error) {
	if err := git.ValidateName(branch); err != nil {
		return "", err
	}
	r, err := m.fetchRunner(ctx)
	if err != nil {
		return "", err
	}
	out, err := r.Run(ctx, m.Dir, "ls-remote", "--exit-code", "--heads", "origin", "refs/heads/"+branch)
	if err = m.scrub(err); err != nil {
		return "", fmt.Errorf("session: branch %q not on the remote: %w", branch, err)
	}
	if f := strings.Fields(out); len(f) >= 2 && f[1] == "refs/heads/"+branch {
		return f[0], nil
	}
	return "", fmt.Errorf("session: ls-remote of %q returned %q", branch, out)
}
