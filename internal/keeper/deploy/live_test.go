package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

type liveCall struct {
	repo, commit string
	history      []string
}

// liveFake stands in for foremand's /v1/keeper/live: it records what the keeper
// sends and answers with the titles of the requirements it made live.
type liveFake struct {
	mu     sync.Mutex
	calls  []liveCall
	titles []string
	err    error
}

func (f *liveFake) live(_ context.Context, repo, commit string, history []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, liveCall{repo, commit, history})
	return f.titles, f.err
}

func (f *liveFake) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

// test:keeper-live-notice-names-requirements (D-331): a good deploy reports the
// deployed commit and its history to foremand and the ONE deploy notice names
// the requirements that went live.
func TestKeeperLiveNoticeNamesRequirements(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	first := r.commit("ok")
	r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)
	f := &liveFake{titles: []string{"加入重试", "修复导出"}}
	r.dep.Live = f.live
	second := r.commit("ok", "x.txt")
	r.mu.Lock()
	r.notes = nil
	r.mu.Unlock()
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultOK {
		t.Fatalf("deploy: %+v", res)
	}
	if f.n() != 1 || f.calls[0].commit != second || f.calls[0].repo != "acme/app" {
		t.Fatalf("live calls: %+v", f.calls)
	}
	if h := strings.Join(f.calls[0].history, " "); !strings.Contains(h, first) || !strings.Contains(h, second) {
		t.Fatalf("history lacks the deployed commits: %q", h)
	}
	notes := r.notices()
	if strings.Count(notes, "已上线") != 1 || !strings.Contains(notes, "加入重试") || !strings.Contains(notes, "修复导出") {
		t.Fatalf("want one notice naming both requirements: %q", notes)
	}
}

// test:keeper-live-failure-keeps-deploy (D-331): foremand being unreachable
// never fails a deploy that passed its health check.
func TestKeeperLiveFailureKeepsDeploy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	r.dep.Live = (&liveFake{err: errors.New("foremand down")}).live
	r.commit("ok")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultOK || !strings.Contains(r.notices(), "已上线") {
		t.Fatalf("result %+v notices %q", res, r.notices())
	}
}

// test:keeper-live-rollback-marks-nothing (D-331): a rolled-back deploy marks
// no requirement live.
func TestKeeperLiveRollbackMarksNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	r.commit("ok")
	r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)
	f := &liveFake{titles: []string{"不该出现"}}
	r.dep.Live = f.live
	r.commit("crash")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultRolledBack {
		t.Fatalf("deploy: %+v", res)
	}
	if f.n() != 0 || strings.Contains(r.notices(), "不该出现") {
		t.Fatalf("a rolled-back deploy reported live: calls %d, notices %q", f.n(), r.notices())
	}
}

// test:keeper-live-migration-batch-no-rollback (D-331): when the migration ran,
// a failed settle is not rolled back (the schema moved on); the owner is told.
func TestKeeperLiveMigrationBatchNoRollback(t *testing.T) {
	t.Parallel()
	m := newMigrationRig(t)
	m.commit("ok")
	m.deploy(true)
	f := &liveFake{}
	m.dep.Live = f.live
	bad := m.commit("crash", "migrations/0002.sql")
	for _, res := range m.deploy(false) {
		if res.Result == ResultRolledBack {
			t.Fatalf("a migration batch was rolled back: %+v", res)
		}
	}
	cur, err := os.Readlink(filepath.Join(m.a.Dir, "current"))
	if err != nil || !strings.HasSuffix(cur, bad) {
		t.Fatalf("current = %q (%v), want it left on %s", cur, err, bad)
	}
	if n := m.notices(); !strings.Contains(n, "没有自动回滚") || f.n() != 0 {
		t.Fatalf("owner not told or live reported: %q calls %d", n, f.n())
	}
}
