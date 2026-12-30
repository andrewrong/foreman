// Package integrate is foremand's own integration directory: a non-bare
// --shared clone of the mirror in which session commits are fetched, squashed,
// rebased and pushed. It is never the owner's checkout, and git is never run
// with a session repo as cwd (D-045, D-050, D-056).
package integrate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// StepRefPrefix is the namespace local refs fetched from session repos must use.
const StepRefPrefix = "refs/foreman/"

// Dir is an initialised integration directory.
type Dir struct {
	Path    string
	Default string // default branch of the project (never pushed to)
	r       *git.Runner

	mu     sync.Mutex
	halted bool
	store  HaltStore // nil: the halt lives in memory only
	token  string    // push credential (UseToken); never written anywhere
	guard  PushGuard // UsePushGuard; nil refuses every push

	packLimit int // repack after a fetch once more packs than this

	memo memo // answers about ranges of full object ids (Remember)
}

// DefaultPackLimit is how many packs the directory may hold before a fetch
// repacks it (D-603).
const DefaultPackLimit = 50

// UsePackLimit sets the pack count above which a fetch repacks the directory.
func (d *Dir) UsePackLimit(n int) {
	d.mu.Lock()
	d.packLimit = n
	d.mu.Unlock()
}

// maintain repacks the directory after a fetch into it; see
// git.Runner.RepackAbove.
func (d *Dir) maintain(ctx context.Context) {
	d.mu.Lock()
	lim := d.packLimit
	d.mu.Unlock()
	d.r.RepackAbove(ctx, d.Path, filepath.Join(d.Path, ".git"), lim)
}

// Init clones the mirror (--shared) into path. The "mirror" remote is the
// mirror; "origin" is re-pointed at the real remote URL, which is the only
// push destination. Identity is the commit identity for squash/rebase.
func Init(ctx context.Context, r *git.Runner, m *session.Mirror, path string, id git.Identity) (*Dir, error) {
	def, err := m.TargetBranch(ctx)
	if err != nil {
		return nil, err
	}
	url, err := m.RemoteURL(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err == nil {
		return nil, fmt.Errorf("integrate: dir exists: %s", path)
	}
	// D-600: made next to path and renamed into place only when complete, so a
	// failure or crash after the clone leaves no half-made directory for Open to
	// refuse and for the next start to trip over.
	stage, finish, err := session.BeginStage(path)
	if err != nil {
		return nil, err
	}
	d := &Dir{Path: path, Default: def, r: r.WithIdentity(id), packLimit: DefaultPackLimit}
	if err := finish(d.clone(ctx, r, m, stage, url)); err != nil {
		return nil, err
	}
	return d, nil
}

// clone makes the integration checkout at dir and points its remotes.
func (d *Dir) clone(ctx context.Context, r *git.Runner, m *session.Mirror, dir, url string) error {
	if _, err := r.Run(ctx, "", "clone", "--shared", "--no-checkout", "--", m.Dir, dir); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"remote", "rename", "origin", "mirror"},
		{"remote", "add", "origin", url},
		{"config", "push.default", "nothing"},
	} {
		if _, err := d.r.Run(ctx, dir, args...); err != nil {
			return err
		}
	}
	return nil
}

// SyncFromMirror updates refs/remotes/mirror/* from the (already updated) mirror.
func (d *Dir) SyncFromMirror(ctx context.Context) error {
	if _, err := d.r.Run(ctx, d.Path, "fetch", "--prune", "--no-tags", "mirror"); err != nil {
		return err
	}
	d.maintain(ctx)
	return nil
}

// FetchFromSession fetches refs/heads/<branch> of a session repo into the
// local ref localRef (under refs/foreman/) and returns its sha, or a
// *HeadError when the session's HEAD has commits the branch lacks. The session
// repo is only a fetch source (a path argument); it is never the cwd, and the
// hardened -c options also reach the spawned upload-pack.
func (d *Dir) FetchFromSession(ctx context.Context, sessionRepo, branch, localRef string) (string, error) {
	if err := git.ValidateName(branch); err != nil {
		return "", err
	}
	if err := git.ValidateName(localRef); err != nil || !strings.HasPrefix(localRef, StepRefPrefix) {
		return "", git.ErrInvalidName
	}
	if !filepath.IsAbs(sessionRepo) {
		return "", fmt.Errorf("integrate: session repo path must be absolute: %q", sessionRepo)
	}
	// sessionHead fetches the branch too, once HEAD is known to be on it (D-668).
	if err := d.sessionHead(ctx, sessionRepo, branch, localRef); err != nil {
		return "", err
	}
	d.maintain(ctx)
	return d.r.Line(ctx, d.Path, "rev-parse", "--verify", "--end-of-options", localRef+"^{commit}")
}

// ensureBranch makes refs/heads/<branch> exist locally, starting from the
// mirror's copy of the branch or, failing that, the mirror's default branch.
func (d *Dir) ensureBranch(ctx context.Context, branch string) error {
	if _, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return nil
	}
	_, err := d.r.Run(ctx, d.Path, "update-ref", "refs/heads/"+branch, d.startRef(ctx, branch))
	return err
}

// startRef is where a requirement branch that does not exist yet would start:
// the mirror's copy of the branch, else the mirror's default branch.
func (d *Dir) startRef(ctx context.Context, branch string) string {
	start := "refs/remotes/mirror/" + branch
	if _, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "--quiet", start); err != nil {
		start = "refs/remotes/mirror/" + d.Default
	}
	return start
}
