package launch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// cancelAt runs the warm-up and cancels it once the fifo at ready is written.
func cancelAt(t *testing.T, ready string, w Warm) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, running := make(chan error, 1), make(chan error, 1)
	var log string
	go func() {
		res, err := WarmCache(ctx, w)
		log = res.Log + " " + strings.Join(res.LangFailed, "; ")
		done <- err
	}()
	go func() { _, err := os.ReadFile(ready); running <- err }() // blocks until the step is running
	select {
	case err := <-running:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("the warm-up ended before the step ran: %v\n%s", err, log)
	}
	cancel()
	return <-done
}

// D-687 (e): a cancelled tool build ends the go command with its children and
// leaves no version marked warmed.
func TestCancelledWarmKillsToolChildren(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	ready, alive, survived := filepath.Join(e.root, "ready"), filepath.Join(e.root, "alive"), filepath.Join(e.root, "survived")
	for _, f := range []string{ready, alive} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(e.root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// The tool build leaves a child that holds "alive" open and, if nothing
	// kills it, writes "survived" five seconds later.
	script := "#!/bin/sh\ncase \"$*\" in\n*' tool') ( exec 3>'" + alive + "'; echo >'" + ready + "'; /bin/sleep 5; : >'" + survived +
		"' ) >/dev/null 2>&1 &\n  wait ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_, _ = os.ReadFile(alive) // EOF when the last holder is gone
	}()
	err := cancelAt(t, ready, Warm{Master: e.master, Src: e.repo, Commit: "c1", Path: bin})
	if err == nil {
		t.Error("a cancelled warm-up reported success")
	}
	<-gone
	if _, err := os.Stat(survived); err == nil {
		t.Error("the child of the go command outlived the cancelled warm-up")
	}
	if WarmCurrent(e.master, "c1") {
		t.Error("a cancelled warm-up left its commit marked warmed")
	}
}

// D-687 (e): a failing language warm-up does not fail a warm-up, but a cancelled
// one does: the commit is not marked warmed.
func TestCancelledLangWarmLeavesNoWarmedVersion(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	if err := os.Remove(filepath.Join(e.repo, "go.mod")); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(e.root, "ready")
	if err := syscall.Mkfifo(ready, 0o600); err != nil {
		t.Fatal(err)
	}
	err := cancelAt(t, ready, Warm{Master: e.master, Src: e.repo, Commit: "c1", Path: e.path,
		Langs: []LangWarm{{Lang: "node", Dir: ".", Commands: [][]string{{"/bin/sh", "-c", "echo >'" + ready + "'; exec /bin/sleep 30"}}}},
		Sandbox: &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: e.path, DenyWrite: []string{e.master}, GoFlags: policy.DefaultGoFlags,
			SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}})
	if err == nil {
		t.Error("a cancelled warm-up reported success")
	}
	if WarmCurrent(e.master, "c1") {
		t.Error("a cancelled warm-up left its commit marked warmed")
	}
}
