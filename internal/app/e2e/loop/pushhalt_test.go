package loop

import (
	"context"
	"database/sql"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// TestPushHaltSurvivesRestart: a push that moves the default branch halts all
// pushes of the project (D-050). The flag lives in global.db, so a restarted
// daemon refuses to push until the owner clears it.
func TestPushHaltSurvivesRestart(t *testing.T) {
	t.Parallel()
	e := newCrashEnv(t, false)
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	// A hostile remote: whatever is pushed, main moves along with it.
	hook := "#!/bin/sh\n" + gitBin + " update-ref refs/heads/main \"$(" + gitBin + " rev-parse refs/heads/foreman/" + ReqID + ")\"\n"
	testkit.WriteFileMode(t, filepath.Join(e.f.Remote, "hooks", "post-receive"), hook, 0o700)

	app1, _ := e.open()
	Seed(t, app1, e.clk)
	// The blueprint's publish step turns the failed push into an infra event, so the halt
	// shows in the integration directory and global.db rather than in Tick's error.
	for i := 0; i < 60 && !app1.Integ.Halted(); i++ {
		e.clk.Advance(5 * time.Second)
		if _, err := app1.Sched.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		app1.Sched.WaitSessions()
	}
	if !app1.Integ.Halted() {
		t.Fatal("pushes not halted after the push moved the default branch")
	}
	var branch, after string
	err = app1.Stores.Global.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT branch, after_sha FROM push_halt WHERE project = 'p'`).Scan(&branch, &after)
	})
	if err != nil || branch != "main" || after != e.f.RemoteSHA("refs/heads/main") {
		t.Fatalf("persisted halt: branch %q after %q err %v, want main %q", branch, after, err, e.f.RemoteSHA("refs/heads/main"))
	}
	e.crash(app1)

	app2, _ := e.open()
	if !app2.Integ.Halted() {
		t.Fatal("the halt did not survive the restart")
	}
	tip := e.f.RemoteSHA("refs/heads/foreman/" + ReqID)
	for i := 0; i < 5; i++ { // past every infra backoff: the daemon retries and is refused
		e.clk.Advance(time.Hour)
		if _, err := app2.Sched.Tick(context.Background()); err != nil && !errors.Is(err, integrate.ErrPushHalted) {
			t.Fatal(err)
		}
		app2.Sched.WaitSessions()
	}
	if got := e.f.RemoteSHA("refs/heads/foreman/" + ReqID); got != tip {
		t.Errorf("a halted daemon pushed: %s -> %s", tip, got)
	}
	if !app2.Integ.Halted() {
		t.Error("the halt was lifted without the owner")
	}
	if err := app2.Integ.ResumePushes(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.crash(app2)

	app3, _ := e.open()
	if app3.Integ.Halted() {
		t.Error("halt still in force after the owner cleared it")
	}
}
