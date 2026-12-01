package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// refreshRig is a mirror of a local bare remote the owner pushes to, with an
// injected clock.
type refreshRig struct {
	t      *testing.T
	r      *git.Runner
	clk    *clock.Fake
	remote string
	work   string
	m      *Mirror
	ref    Refresher
	logs   []string
	pushes int
}

func newRefreshRig(t *testing.T) *refreshRig {
	t.Helper()
	r := newRunner(t)
	remote := seedRemote(t, r)
	m, err := CloneMirror(context.Background(), r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	g := &refreshRig{t: t, r: r, clk: clock.NewFake(time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)), remote: remote, work: remoteWork(t, r, remote), m: m}
	m.UseClock(g.clk)
	g.tick(context.Background()) // the daemon's first round: nothing is due yet
	return g
}

func (g *refreshRig) tick(ctx context.Context) {
	g.t.Helper()
	g.ref.Tick(ctx, g.clk, "demo", g.m, func(f string, a ...any) { g.logs = append(g.logs, fmt.Sprintf(f, a...)) })
	g.ref.Wait()
}

func (g *refreshRig) push() string {
	g.pushes++
	return pushCommit(g.t, g.r, g.work, "p"+string(rune('a'+g.pushes))+".txt")
}

func (g *refreshRig) wantHead(want, why string) {
	g.t.Helper()
	if got, err := g.m.BranchSHA(context.Background(), "main"); err != nil || got != want {
		g.t.Fatalf("%s: mirror head %q (%v), want %s", why, got, err, want)
	}
}

func TestIdleMirrorRefreshFetchesWhenTenMinutesStale(t *testing.T) {
	g := newRefreshRig(t)
	start, _ := g.m.BranchSHA(context.Background(), "main")
	want := g.push() // the owner pushes while foreman is idle
	g.clk.Advance(RefreshEvery - time.Minute)
	g.tick(context.Background())
	g.wantHead(start, "before the period")
	g.clk.Advance(time.Minute)
	g.tick(context.Background())
	g.wantHead(want, "after the period")
	if len(g.logs) != 0 {
		t.Fatalf("a good refresh logged: %v", g.logs)
	}
}

func TestIdleMirrorRefreshCountsAnyUpdate(t *testing.T) {
	g := newRefreshRig(t)
	start, _ := g.m.BranchSHA(context.Background(), "main")
	g.clk.Advance(8 * time.Minute)
	mustErr(t, g.m.Update(context.Background())) // a stage's fetch
	g.push()
	g.clk.Advance(8 * time.Minute) // 16 minutes since the start, 8 since the stage fetch
	g.tick(context.Background())
	g.wantHead(start, "8 minutes after a stage fetch")
}

func TestIdleMirrorRefreshFailureBacksOffAndStaysQuiet(t *testing.T) {
	g := newRefreshRig(t)
	moved := g.remote + ".away"
	mustErr(t, os.Rename(g.remote, moved))
	g.clk.Advance(RefreshEvery)
	g.tick(context.Background())
	if len(g.logs) != 1 || !strings.Contains(g.logs[0], "mirror refresh") {
		t.Fatalf("logs after a failed refresh = %v, want one line", g.logs)
	}
	mustErr(t, os.Rename(moved, g.remote))
	want := g.push()
	g.clk.Advance(RefreshEvery - time.Minute)
	g.tick(context.Background()) // still backing off
	if got, _ := g.m.BranchSHA(context.Background(), "main"); got == want {
		t.Fatal("retried before the period after a failure")
	}
	g.clk.Advance(time.Minute)
	g.tick(context.Background())
	g.wantHead(want, "after the retry")
	if len(g.logs) != 1 {
		t.Fatalf("logs = %v, want only the first failure", g.logs)
	}
}

func TestIdleMirrorRefreshStopsWithTheDaemon(t *testing.T) {
	g := newRefreshRig(t)
	start, _ := g.m.BranchSHA(context.Background(), "main")
	g.push()
	g.clk.Advance(time.Hour)
	ctx, stop := context.WithCancel(context.Background())
	stop() // shutdown: no new fetch starts
	g.tick(ctx)
	g.wantHead(start, "after the daemon's context ended")
}
