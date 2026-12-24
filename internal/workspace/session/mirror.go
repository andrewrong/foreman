// Package session manages foremand's bare mirror and the per-requirement
// session repos cloned from it (D-045, D-050).
package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// Mirror is foremand's bare repo at <home>/projects/<p>/repo.git.
type Mirror struct {
	Dir string
	r   *git.Runner

	mu     sync.Mutex
	token  string // fetch credential, see UseToken
	clk    clock.Clock
	last   time.Time     // end of the last successful fetch, see LastUpdate
	every  time.Duration // how often the owner of this mirror fetches it, see StaleAfter
	target string        // configured target_branch (D-205); empty: the HEAD branch

	// gate keeps fetches and ImportBranch of this mirror one at a time within
	// the process: two git processes writing the same ref fail on its lock.
	gate chan struct{}

	packLimit int // repack after a fetch once more packs than this, see maintain
}

// DefaultPackLimit is how many packs a mirror may hold before the next fetch
// repacks it (D-603). Every pack is an open file for each git process that
// reads the mirror or a borrower of it.
const DefaultPackLimit = 50

// MirrorDir returns the conventional mirror path for project p under home.
func MirrorDir(home, project string) string {
	return filepath.Join(home, "projects", project, "repo.git")
}

// OpenMirror wraps an existing bare mirror.
func OpenMirror(r *git.Runner, dir string) *Mirror {
	return &Mirror{Dir: dir, r: r, gate: make(chan struct{}, 1), packLimit: DefaultPackLimit}
}

// UsePackLimit sets the pack count above which a fetch repacks the mirror.
func (m *Mirror) UsePackLimit(n int) {
	m.mu.Lock()
	m.packLimit = n
	m.mu.Unlock()
}

// UseClock sets the clock LastUpdate reads; without one it stays zero.
func (m *Mirror) UseClock(c clock.Clock) {
	m.mu.Lock()
	m.clk = c
	m.mu.Unlock()
}

// UseClockEvery is UseClock for a mirror fetched every period instead of every
// RefreshEvery (a tracking-only project, D-125): StaleAfter scales with it.
func (m *Mirror) UseClockEvery(c clock.Clock, every time.Duration) {
	m.UseClock(c)
	m.mu.Lock()
	m.every = every
	m.mu.Unlock()
}

// StaleAfter is how long after the last fetch the mirror counts as not
// refreshed: two of its fetch periods (RefreshEvery unless UseClockEvery).
func (m *Mirror) StaleAfter() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.every > 0 {
		return 2 * m.every
	}
	return 2 * RefreshEvery
}

// LastUpdate is when the last fetch (Update or Refetch, from any caller)
// succeeded; zero when none has since UseClock.
func (m *Mirror) LastUpdate() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last
}

// lock waits for the mirror's fetch gate; a cancelled ctx ends the wait.
func (m *Mirror) lock(ctx context.Context) error {
	select {
	case m.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Mirror) unlock() { <-m.gate }

func (m *Mirror) stamp() {
	m.mu.Lock()
	if m.clk != nil {
		m.last = m.clk.Now()
	}
	m.mu.Unlock()
}

// CloneMirror creates the bare mirror from a remote URL or local path. Only
// refs/heads/* are tracked: +refs/heads/*:refs/heads/*.
func CloneMirror(ctx context.Context, r *git.Runner, dir, source string) (*Mirror, error) {
	return CloneMirrorWithToken(ctx, r, dir, source, "")
}

// CloneMirrorWithToken is CloneMirror for a private https remote: the clone
// authenticates exactly as Update does (git.AuthEnv, environment of the clone
// process only; never argv, never the mirror's config), the error is scrubbed
// of the token, and the returned mirror keeps the token for later fetches.
// An empty token clones without credentials.
func CloneMirrorWithToken(ctx context.Context, r *git.Runner, dir, source, token string) (*Mirror, error) {
	if token != "" && !git.ValidToken(token) {
		return nil, errors.New("session: invalid fetch token")
	}
	if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("session: mirror dir exists: %s", dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	cr := r
	if token != "" {
		env, err := git.AuthEnv(source, token)
		if errors.Is(err, git.ErrOriginCredentials) {
			return nil, errors.New("session: remote URL embeds credentials")
		}
		if err != nil {
			return nil, err
		}
		if env != nil {
			cr = r.WithEnv(env...)
		}
	}
	if _, err := cr.Run(ctx, "", "clone", "--bare", "--no-tags", "--", source, dir); err != nil {
		return nil, git.ScrubToken(err, token)
	}
	if err := r.SetConfig(ctx, filepath.Join(dir, "config"), "remote.origin.fetch", "+refs/heads/*:refs/heads/*"); err != nil {
		return nil, err
	}
	m := OpenMirror(r, dir)
	if token != "" {
		m.token = token
	}
	return m, nil
}

// Update fetches from the remote into the mirror (hardened, pruning),
// authenticating with the token of UseToken when one is set. It waits for a
// fetch already running on this mirror, as long as ctx lives.
func (m *Mirror) Update(ctx context.Context) error { return m.fetch(ctx, true) }

// Refetch is the idle refresh: it fetches only the default branch, with an
// explicit forced refspec, and prunes nothing. Every other ref is left alone,
// so a foreman/<req> branch ImportBranch put into the mirror (newer than, or
// absent from, the remote) is neither deleted nor reset to the remote's older
// tip. Other branches catch up at the next stage's Update.
func (m *Mirror) Refetch(ctx context.Context) error { return m.fetch(ctx, false) }

func (m *Mirror) fetch(ctx context.Context, prune bool) error {
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.unlock()
	r, err := m.fetchRunner(ctx)
	if err != nil {
		return err
	}
	args := []string{"-c", "fetch.fsckObjects=true", "fetch"}
	var refspec []string
	if prune {
		args = append(args, "--prune")
	} else {
		def, derr := m.DefaultBranch(ctx)
		if derr != nil {
			return derr
		}
		refspec = []string{"+refs/heads/" + def + ":refs/heads/" + def}
		if tgt := m.target; tgt != "" && tgt != def { // D-205: the target branch is tracked like the default one
			refspec = append(refspec, "+refs/heads/"+tgt+":refs/heads/"+tgt)
		}
	}
	args = append(args, "--no-tags", "origin")
	_, err = r.Run(ctx, m.Dir, append(args, refspec...)...)
	if err = m.scrub(err); err != nil {
		return err
	}
	m.stamp()
	m.maintain(ctx)
	return nil
}

// ImportBranch fetches refs/heads/<branch> of another foremand-owned repo
// (the integration directory) into the same branch of the mirror, so a later
// clone --shared sees it. The source is only a path argument; the hardened
// -c options reach the spawned upload-pack. A failure leaves the mirror as it
// was. Mirror.Update prunes branches absent from the remote and force-updates
// the rest, so the imported branch lives only until the next Update (the PR
// push publishes it); Refetch never touches it.
func (m *Mirror) ImportBranch(ctx context.Context, srcRepo, branch string) error {
	if err := git.ValidateName(branch); err != nil {
		return err
	}
	if !filepath.IsAbs(srcRepo) {
		return fmt.Errorf("session: source repo path must be absolute: %q", srcRepo)
	}
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.unlock()
	_, err := m.r.Run(ctx, m.Dir, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags", "--no-recurse-submodules",
		"--", srcRepo, "+refs/heads/"+branch+":refs/heads/"+branch)
	if err != nil {
		return err
	}
	m.maintain(ctx)
	return nil
}

// UseTarget sets the project's target_branch (D-205); empty restores the
// default. It must be called before the mirror is shared with other goroutines.
func (m *Mirror) UseTarget(branch string) {
	m.mu.Lock()
	m.target = branch
	m.mu.Unlock()
}

// TargetBranch is the branch PRs are based on and requirement branches start
// from (D-205): the configured target_branch, else the mirror's HEAD branch.
func (m *Mirror) TargetBranch(ctx context.Context) (string, error) {
	m.mu.Lock()
	t := m.target
	m.mu.Unlock()
	if t != "" {
		return t, nil
	}
	return m.DefaultBranch(ctx)
}

// DefaultBranch is the branch the mirror's HEAD points at.
func (m *Mirror) DefaultBranch(ctx context.Context) (string, error) {
	return m.r.Line(ctx, m.Dir, "symbolic-ref", "--short", "HEAD")
}

// RemoteURL is the URL of the mirror's origin.
func (m *Mirror) RemoteURL(ctx context.Context) (string, error) {
	return m.r.Line(ctx, m.Dir, "config", "--get", "remote.origin.url")
}

// BranchSHA resolves refs/heads/<branch> in the mirror.
func (m *Mirror) BranchSHA(ctx context.Context, branch string) (string, error) {
	if err := git.ValidateName(branch); err != nil {
		return "", err
	}
	sha, err := m.r.Line(ctx, m.Dir, "rev-parse", "--verify", "--end-of-options", "refs/heads/"+branch+"^{commit}")
	var ge *git.Error
	if errors.As(err, &ge) {
		return "", fmt.Errorf("session: branch %q not in mirror: %w", branch, err)
	}
	return sha, err
}
