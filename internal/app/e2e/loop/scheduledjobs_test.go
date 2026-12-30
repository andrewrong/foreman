package loop

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/testkit"
)

// The daemon runs a scheduled job off its loop, leaves a note about its
// failure, shows it in "foreman status" and, stopping, kills and reports a job
// that still runs (D-693).
func TestScheduledJobsDaemonLoop(t *testing.T) {
	dir := t.TempDir()
	program, release := filepath.Join(dir, "backup.sh"), filepath.Join(dir, "release")
	started := filepath.Join(dir, "started")
	testkit.WriteFileMode(t, program, "#!/bin/sh\necho s >'"+started+"'\nread x <'"+release+"'\necho disk-full\nexit 3\n", 0o700)
	for _, fifo := range []string{release, started} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	running := func() { // blocks until the script runs
		if _, err := os.ReadFile(started); err != nil {
			t.Fatal(err)
		}
	}
	var at string
	s := NewScenarioTuned(t, NoSeed, func(c *app.Config) {
		at = c.Clock.Now().Add(30 * time.Minute).Format("15:04")
		c.Jobs = []schema.Job{{Name: "backup", Program: program, At: at, Timeout: schema.Duration(24 * 30 * time.Hour)}}
	})
	ticks, done := make(chan struct{}, 100), make(chan error, 1)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	out := &jobLog{failed: make(chan struct{}, 10)}
	go func() {
		done <- s.App.Serve(ctx, s.Cfg, app.LoopOptions{Tick: time.Hour, Out: out, OnTick: func(bool, error) { ticks <- struct{}{} }})
	}()
	next := func(d time.Duration) {
		s.Clk.Advance(d)
		<-ticks
	}
	home := testkit.ShortDir(t, "sj")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	src := s.App.StatusViews(s.Cfg, home) // what the daemon serves status from
	sctx, sstop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- server.Serve(sctx, ln, src.Handler()) }()
	t.Cleanup(func() { sstop(); <-served })
	status := func() string {
		var b bytes.Buffer
		if err := client.Status(context.Background(), home, s.Clk, time.UTC, stages.ProcAlive, &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	jobNotes := func() []note.Note {
		n, err := note.Store{DB: s.App.Stores.Work, Clock: s.Clk}.Open(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(n, func(n note.Note) bool { return n.From != "job:backup" })
	}

	<-ticks
	next(time.Hour) // the job starts and blocks
	running()
	next(time.Hour) // and the loop goes on
	if got := status(); !strings.Contains(got, "定时任务\n  backup：运行中") {
		t.Fatalf("status:\n%s", got)
	}
	if err := os.WriteFile(release, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	<-out.failed // everything of the run is saved
	n := jobNotes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "退出码 3") || !strings.Contains(n[0].Text, "disk-full") {
		t.Fatalf("notes = %+v", n)
	}
	if got := status(); !strings.Contains(got, "失败（退出码 3）；下次 ") {
		t.Errorf("status:\n%s", got)
	}
	if strings.Contains(out.String(), "disk-full") {
		t.Errorf("the job's output is in the daemon's log:\n%s", out.String())
	}

	if err := (note.Store{DB: s.App.Stores.Work, Clock: s.Clk}).Done(context.Background(), n[0].ID); err != nil {
		t.Fatal(err)
	}
	next(24 * time.Hour) // the next slot: the job blocks again
	running()
	stop() // the daemon stops
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := jobNotes(); len(n) != 1 || !strings.Contains(n[0].Text, "被中断") {
		t.Fatalf("notes after the stop = %+v", n)
	}
}

// jobLog is the daemon's output; it says when the failed run is over.
type jobLog struct {
	SyncBuf
	failed chan struct{}
}

func (l *jobLog) Write(p []byte) (int, error) {
	n, err := l.SyncBuf.Write(p)
	if strings.Contains(string(p), "job backup: failed") {
		l.failed <- struct{}{}
	}
	return n, err
}
