package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

func packCount(t *testing.T, dir string) int {
	t.Helper()
	ps, err := filepath.Glob(filepath.Join(dir, "objects", "pack", "*.pack"))
	mustErr(t, err)
	return len(ps)
}

func pushOn(t *testing.T, r *git.Runner, work, branch, name string) string {
	t.Helper()
	ctx := context.Background()
	mustErr(t, os.WriteFile(filepath.Join(work, name), []byte(name), 0o600))
	must(r.Run(ctx, work, "add", "-A"))
	must(r.Run(ctx, work, "commit", "-q", "-m", name))
	must(r.Run(ctx, work, "push", "-q", "origin", "HEAD:refs/heads/"+branch))
	return must(r.Line(ctx, work, "rev-parse", "HEAD"))
}

// piledMirror is a mirror of a seeded remote with the given pack limit whose
// fetches each keep their own pack (like a fetch of 100+ objects does).
func piledMirror(t *testing.T, r *git.Runner, limit int) (*Mirror, string) {
	t.Helper()
	ctx := context.Background()
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	m.UsePackLimit(limit)
	mustErr(t, r.SetConfig(ctx, filepath.Join(m.Dir, "config"), "transfer.unpackLimit", "1"))
	return m, remote
}

// TestMirrorUpdateRepacksPastThreshold: a mirror that piled up packs (one per
// fetch) is repacked by the next Update, and a borrower (clone --shared) whose
// ref points at an object the mirror no longer reaches keeps a valid repo.
func TestMirrorUpdateRepacksPastThreshold(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	m, remote := piledMirror(t, r, 5)

	work := remoteWork(t, r, remote)
	tip := pushOn(t, r, work, "gone", "only-in-borrower")
	must(r.Run(ctx, m.Dir, "fetch", "-q", "origin", "refs/heads/gone:refs/heads/gone"))

	borrower := filepath.Join(t.TempDir(), "borrower")
	must(r.Run(ctx, "", "clone", "-q", "--shared", "--no-checkout", "--", m.Dir, borrower))
	must(r.Run(ctx, borrower, "update-ref", "refs/heads/mine", tip))
	must(r.Run(ctx, work, "push", "-q", "origin", "--delete", "gone")) // the mirror stops reaching tip

	must(r.Run(ctx, work, "reset", "-q", "--hard", "origin/main")) // main must not contain tip
	for i := 0; i < 8; i++ {
		pushCommit(t, r, work, "f"+string(rune('a'+i)))
		must(r.Run(ctx, m.Dir, "fetch", "-q", "origin", "refs/heads/main:refs/heads/main"))
	}
	if n := packCount(t, m.Dir); n <= 5 {
		t.Fatalf("setup: want more than 5 packs in the mirror, got %d", n)
	}

	mustErr(t, m.Update(ctx)) // prunes gone, then maintains
	if _, err := m.BranchSHA(ctx, "gone"); err == nil {
		t.Fatal("setup: the mirror still reaches the borrower's commit through refs/heads/gone")
	}
	if n := packCount(t, m.Dir); n > 5 {
		t.Fatalf("mirror holds %d packs after Update, want at most 5", n)
	}
	if _, err := r.Run(ctx, borrower, "cat-file", "-e", tip+"^{commit}"); err != nil {
		t.Fatalf("borrower lost its object: %v", err)
	}
	if out, err := r.Run(ctx, borrower, "fsck", "--full", "--no-dangling"); err != nil {
		t.Fatalf("borrower fsck: %v\n%s", err, out)
	}
}

// TestMirrorImportBranchRepacksPastThreshold: ImportBranch is a fetch too.
func TestMirrorImportBranchRepacksPastThreshold(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	m, remote := piledMirror(t, r, 3)
	work := remoteWork(t, r, remote)
	for i := 0; i < 6; i++ {
		pushCommit(t, r, work, "g"+string(rune('a'+i)))
		must(r.Run(ctx, m.Dir, "fetch", "-q", "origin", "refs/heads/main:refs/heads/main"))
	}
	mustErr(t, m.ImportBranch(ctx, work, "main"))
	if n := packCount(t, m.Dir); n > 3 {
		t.Fatalf("mirror holds %d packs after ImportBranch, want at most 3", n)
	}
}

// TestMirrorRefetchRepacksPastThreshold: the idle Refetch is a fetch too.
func TestMirrorRefetchRepacksPastThreshold(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	m, remote := piledMirror(t, r, 3)
	work := remoteWork(t, r, remote)
	for i := 0; i < 6; i++ {
		pushCommit(t, r, work, "h"+string(rune('a'+i)))
		must(r.Run(ctx, m.Dir, "fetch", "-q", "origin", "refs/heads/main:refs/heads/main"))
	}
	mustErr(t, m.Refetch(ctx))
	if n := packCount(t, m.Dir); n > 3 {
		t.Fatalf("mirror holds %d packs after Refetch, want at most 3", n)
	}
}

// packRunner is newRunner with a Logf collector and a hook on the repack call.
func packRunner(t *testing.T, repack func(git.Command) (git.Result, bool), logs *[]string) *git.Runner {
	t.Helper()
	r, err := git.New(git.Config{
		Home: filepath.Join(t.TempDir(), "home"),
		Exec: func(ctx context.Context, c git.Command) (git.Result, error) {
			for _, a := range c.Args {
				if a == "repack" {
					if res, ok := repack(c); ok {
						return res, nil
					}
				}
			}
			return git.OSExec(ctx, c)
		},
		Logf:  func(f string, a ...any) { *logs = append(*logs, fmt.Sprintf(f, a...)) },
		Ident: &git.Identity{Name: "seed", Email: "seed@users.noreply.example"},
	})
	mustErr(t, err)
	return r
}

func pileUp(t *testing.T, r *git.Runner, limit int) *Mirror {
	t.Helper()
	ctx := context.Background()
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	m.UsePackLimit(limit)
	mustErr(t, r.SetConfig(ctx, filepath.Join(m.Dir, "config"), "transfer.unpackLimit", "1"))
	work := remoteWork(t, r, remote)
	for i := 0; i < limit+3; i++ {
		pushCommit(t, r, work, "p"+string(rune('a'+i)))
		must(r.Run(ctx, m.Dir, "fetch", "-q", "origin", "refs/heads/main:refs/heads/main"))
	}
	return m
}

// TestMirrorPackFailedRepackOnlyLogs: a repack that fails is logged, with the pile-up
// alarm, and the fetch still succeeds.
func TestMirrorPackFailedRepackOnlyLogs(t *testing.T) {
	var logs []string
	r := packRunner(t, func(git.Command) (git.Result, bool) {
		return git.Result{ExitCode: 1, Stderr: []byte("disk full")}, true
	}, &logs)
	m := pileUp(t, r, 3)
	if err := m.Refetch(context.Background()); err != nil {
		t.Fatalf("a failed repack failed the fetch: %v", err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "repack") || !strings.Contains(joined, "disk full") {
		t.Fatalf("failed repack not logged: %q", logs)
	}
	if !strings.Contains(joined, "still holds") {
		t.Fatalf("pile-up alarm missing: %q", logs)
	}
}

// TestMirrorPackPileUpAlarm: maintenance that leaves the pack count above the
// limit raises the alarm; one that works stays silent.
func TestMirrorPackPileUpAlarm(t *testing.T) {
	var logs []string
	r := packRunner(t, func(git.Command) (git.Result, bool) { return git.Result{}, true }, &logs) // repack "succeeds" and does nothing
	m := pileUp(t, r, 3)
	mustErr(t, m.Refetch(context.Background()))
	if len(logs) != 1 || !strings.Contains(logs[0], "still holds") {
		t.Fatalf("want one pile-up alarm, got %q", logs)
	}

	var quiet []string
	r2 := packRunner(t, func(git.Command) (git.Result, bool) { return git.Result{}, false }, &quiet)
	m2 := pileUp(t, r2, 3)
	mustErr(t, m2.Refetch(context.Background()))
	if len(quiet) != 0 {
		t.Fatalf("working repack logged: %q", quiet)
	}
}
