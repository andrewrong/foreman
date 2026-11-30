package client

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:status-shows-session-process (D-148): status shows the pid and whether
// the process is alive for every running session, and flags a Run recorded as
// running without a live process, so the recorded status is never trusted.
func TestStatusShowsSessionProcess(t *testing.T) {
	ctx := context.Background()
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clock.NewFake(tnow()))
	if err != nil {
		t.Fatal(err)
	}
	defer stores.Close()
	seed(t, stores.Work) // r1: a running coder Run

	live := exec.Command("sleep", "30") // a real process
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Process.Kill(); _ = live.Wait() }()
	const start = "t0"
	gone := exec.Command("true") // a real process that has exited
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	for id, pid := range map[string]int{"r2": live.Process.Pid, "r3": gone.Process.Pid} {
		q := fmt.Sprintf(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, pid, pid_start)
			VALUES ('%s', 'R1', 'reviewer', 'running', 1, 'd', 1, '2026-11-28T09:57:00.000000000Z', %d, '%s')`, id, pid, start)
		if err := stores.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	// r1 (from seed) has the pid of the exited process too.
	if err := stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE runs SET pid = ? WHERE id = 'r1'`, gone.Process.Pid)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	st, err := server.Collect(ctx, stores.Work, tnow(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	st.ProbeSessions(func(pid int, _ string) bool { return syscall.Kill(pid, 0) == nil })
	text := Render(st, time.UTC)
	seen := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "r1 "), strings.HasPrefix(line, "r3 "):
			seen++
			if !strings.Contains(line, "运行中但没有进程") {
				t.Errorf("a running Run without a live process is not flagged: %q", line)
			}
		case strings.HasPrefix(line, "r2 "):
			seen++
			if strings.Contains(line, "运行中但没有进程") || !strings.Contains(line, fmt.Sprintf("pid %d 存活", live.Process.Pid)) {
				t.Errorf("a live session is not shown as alive: %q", line)
			}
		}
	}
	if seen != 3 {
		t.Fatalf("expected 3 session lines, got %d in:\n%s", seen, text)
	}
}

// test:status-shows-launching (D-149): a pending Run whose launch lock is held
// shows "启动中"; one without the lock shows "未启动".
func TestStatusShowsLaunching(t *testing.T) {
	ctx := context.Background()
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clock.NewFake(tnow()))
	if err != nil {
		t.Fatal(err)
	}
	defer stores.Close()
	seed(t, stores.Work)
	home := t.TempDir()
	for _, id := range []string{"p1", "p2"} {
		q := fmt.Sprintf(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at)
			VALUES ('%s', 'R1', 'reviewer', 'pending', 1, 'd', 1, '2026-11-28T09:57:00.000000000Z')`, id)
		if err := stores.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, "runs", "p1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "runs", "p1", "launch.lock"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := server.Collect(ctx, stores.Work, tnow(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	st.ProbeLaunch(home)
	seen := 0
	for _, line := range strings.Split(Render(st, time.UTC), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "p1 ") || strings.HasPrefix(line, "p2 ") {
			seen++
		}
		if strings.HasPrefix(line, "p1 ") && !strings.Contains(line, "启动中") {
			t.Errorf("a launch in progress is not shown: %q", line)
		}
		if strings.HasPrefix(line, "p2 ") && (!strings.Contains(line, "未启动") || strings.Contains(line, "启动中")) {
			t.Errorf("a Run with no launch is shown wrongly: %q", line)
		}
	}
	if seen != 2 {
		t.Fatalf("saw %d pending lines, want 2", seen)
	}
}
