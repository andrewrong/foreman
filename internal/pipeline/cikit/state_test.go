package cikit

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type env struct {
	k     *Kit
	clk   *clock.Fake
	sent  []string
	quiet bool
	files map[string]string
	rerr  error
	cfg   schema.Project
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{clk: clock.NewFake(ciNow()), files: map[string]string{"ci.yml": ciYML}}
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), e.clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	e.k = &Kit{DB: stores.Global, Clock: e.clk, Quiet: func() bool { return e.quiet },
		Notify: func(_ context.Context, s string) error { e.sent = append(e.sent, s); return nil }}
	return e
}

func (e *env) src() Source {
	return Source{Project: "p", Cfg: e.cfg, Workflows: func(context.Context) (map[string]string, error) { return e.files, e.rerr }}
}

// test:ci-kit-reminder (D-192): while gaps exist the owner is reminded once a
// day (not in quiet hours); the first reading of the inventory is silent and a
// later change is told once; a file that does not parse is told once and never
// blocks; a read error tells nothing and is retried.
func TestCiKitReminder(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	step := func(d time.Duration) {
		e.clk.Advance(d)
		if err := e.k.Tick(ctx, e.src()); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.k.Tick(ctx, e.src()); err != nil {
		t.Fatal(err)
	}
	if len(e.sent) != 1 || !strings.Contains(e.sent[0], "每天提醒一次") || strings.Contains(e.sent[0], "清单有变化") {
		t.Fatalf("first read: one reminder and no change notice: %v", e.sent)
	}
	step(2 * time.Hour)
	if len(e.sent) != 1 {
		t.Fatalf("no second reminder within a day: %v", e.sent)
	}
	e.quiet = true
	step(25 * time.Hour)
	if len(e.sent) != 1 {
		t.Fatalf("quiet hours postpone the reminder: %v", e.sent)
	}
	e.quiet = false
	step(time.Hour)
	if len(e.sent) != 2 {
		t.Fatalf("the reminder is due after quiet hours: %v", e.sent)
	}
	e.files["extra.yml"] = "on: push\njobs:\n  e2e:\n    steps:\n      - run: make e2e\n"
	step(time.Hour)
	if len(e.sent) != 3 || !strings.Contains(e.sent[2], "清单有变化") || !strings.Contains(e.sent[2], "extra.yml#e2e") {
		t.Fatalf("an inventory change is told once: %v", e.sent)
	}
	step(time.Hour)
	if len(e.sent) != 3 {
		t.Fatalf("the same inventory is not told twice: %v", e.sent)
	}
	e.files["bad.yml"] = "jobs: ["
	step(time.Hour)
	step(time.Hour)
	if len(e.sent) != 4 || !strings.Contains(e.sent[3], "读不懂") {
		t.Fatalf("a parse failure is told once: %v", e.sent)
	}
	e.rerr = errors.New("offline")
	n := len(e.sent)
	e.clk.Advance(time.Hour)
	if err := e.k.Tick(ctx, e.src()); err == nil || len(e.sent) != n {
		t.Fatalf("a read error is returned and tells nothing: %v %v", err, e.sent)
	}
	e.rerr = nil
	step(time.Minute) // retried at once: the failed read saved nothing
	if len(e.sent) != n {
		t.Fatalf("the same unparsable text is not told again: %v", e.sent)
	}
}

func fail(checks ...string) model.Event {
	return model.Event{Name: model.EventL1Fail, FailedChecks: checks}
}

// test:ci-kit-first-run (D-192): a job without a local L0 failing the first CI
// run of a requirement is told at once; a job with an l0 only after two
// requirements failed it within 7 days (drift, once per window); a name that
// matches no job is listed as unknown; only the first CI result of a
// requirement counts.
func TestCiKitFirstRun(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.cfg = schema.Project{CI: []schema.CICheck{{Name: "build", L0: []string{"go", "build", "./..."}}}}
	obs := func(req string, ev model.Event) {
		t.Helper()
		if err := e.k.Observe(ctx, e.src(), req, ev); err != nil {
			t.Fatal(err)
		}
	}
	obs("R-1", fail("lint", "mystery"))
	if len(e.sent) != 1 || !strings.Contains(e.sent[0], "lint") || !strings.Contains(e.sent[0], "mystery") || !strings.Contains(e.sent[0], "未识别") {
		t.Fatalf("no-l0 job and unknown name: %v", e.sent)
	}
	obs("R-1", fail("lint")) // the second result of R-1 is not a first run
	obs("R-2", model.Event{Name: model.EventL1Pass})
	obs("R-2", fail("lint"))
	if len(e.sent) != 1 {
		t.Fatalf("only the first CI result counts: %v", e.sent)
	}
	obs("R-3", fail("build (1.27)"))
	if len(e.sent) != 1 {
		t.Fatalf("one failure of a covered job is not drift: %v", e.sent)
	}
	e.clk.Advance(48 * time.Hour)
	obs("R-4", fail("build (1.26)"))
	if len(e.sent) != 2 || !strings.Contains(e.sent[1], "漂移") {
		t.Fatalf("two first-run failures in 7 days are drift: %v", e.sent)
	}
	obs("R-5", fail("build"))
	if len(e.sent) != 2 {
		t.Fatalf("drift is told once per window: %v", e.sent)
	}
	e.clk.Advance(10 * 24 * time.Hour)
	obs("R-6", fail("build"))
	if len(e.sent) != 2 {
		t.Fatalf("failures older than the window do not add up: %v", e.sent)
	}
}

// test:ci-kit-reminder-short-no-retry (D-192): many gaps give a short reminder
// with a "…还有 N 处" tail; a send that fails is not retried on the next tick.
func TestCiKitReminderShortNoRetry(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	var wf strings.Builder
	wf.WriteString("name: CI\non:\n  pull_request:\njobs:\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&wf, "  job%03d:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make t%03d\n", i, i)
	}
	e.files = map[string]string{"ci.yml": wf.String()}
	tries := 0
	e.k.Notify = func(_ context.Context, s string) error {
		tries++
		if len([]rune(s)) > 1500 {
			t.Errorf("reminder has %d chars", len([]rune(s)))
		}
		if !strings.Contains(s, "还有 292 处") || !strings.Contains(s, "300 处缺口") {
			t.Errorf("summary lacks count or tail: %q", s)
		}
		return errors.New("bad request, Bad Request: message is too long")
	}
	if err := e.k.Tick(ctx, e.src()); err == nil {
		t.Fatal("the failed send is not reported")
	}
	for i := 0; i < 3; i++ {
		e.clk.Advance(2 * time.Hour)
		if err := e.k.Tick(ctx, e.src()); err != nil {
			t.Fatalf("retried: %v", err)
		}
	}
	if tries != 1 {
		t.Fatalf("%d send attempts within a day, want 1", tries)
	}
	e.clk.Advance(25 * time.Hour)
	_ = e.k.Tick(ctx, e.src())
	if tries != 2 {
		t.Fatalf("%d attempts a day later, want 2", tries)
	}
}
