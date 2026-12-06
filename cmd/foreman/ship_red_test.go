package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// test:ship-command-red-and-dry-run (D-329): from the entry point with real
// wiring, --dry-run changes nothing on the remote and prints would-push lines;
// a branch whose red check fails is dropped while the other ships.
func TestShipCommandRedAndDryRun(t *testing.T) {
	e := newShipEnv(t)
	e.git(e.repo, "checkout", "-q", "-b", "task/other", "dev/v1")
	e.write(e.repo, "a/c.go", "package a\n\nfunc C() int { return 3 }\n")
	e.git(e.repo, "add", "-A")
	e.git(e.repo, "commit", "-q", "-m", "other")
	e.git(e.repo, "checkout", "-q", "dev/v1")
	e.write(e.repo, ".local/bin/redcheck.sh", "#!/bin/sh\n[ \"$2\" = task/feature ] && { echo \"no red for $2\"; exit 1; }\nexit 0\n")
	if err := os.Chmod(filepath.Join(e.repo, ".local", "bin", "redcheck.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := e.git(e.remote, "rev-parse", "dev/v1")
	localBefore := e.git(e.repo, "rev-parse", "dev/v1")

	code, out := e.ship("--dry-run", "--skip", "deadcode", "--skip", "advisor", "task/feature", "task/other")
	if code != 0 {
		t.Fatalf("dry-run exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "would push") || !strings.Contains(out, "dropped task/feature") {
		t.Errorf("dry-run output lacks decisions:\n%s", out)
	}
	if got := e.git(e.remote, "rev-parse", "dev/v1"); got != before {
		t.Errorf("dry-run moved the remote: %s -> %s", before, got)
	}
	if got := e.git(e.repo, "rev-parse", "dev/v1"); got != localBefore {
		t.Errorf("dry-run moved local dev/v1: %s -> %s", localBefore, got)
	}
	if e.deployReqs != 0 {
		t.Errorf("dry-run queued a deploy")
	}

	code, out = e.ship("--skip", "deadcode", "--skip", "advisor", "task/feature", "task/other")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.git(e.remote, "show", "dev/v1:a/c.go"); !strings.Contains(got, "func C()") {
		t.Errorf("the surviving branch is not in dev/v1: %q", got)
	}
	if o, err := exec.Command("git", "-C", e.remote, "cat-file", "-e", "dev/v1:a/b.go").CombinedOutput(); err == nil {
		t.Errorf("the dropped branch reached dev/v1: %s", o)
	}

	// --no-red-check exempts the failing branch: it ships.
	e.git(e.repo, "checkout", "-q", "-b", "task/third", "dev/v1")
	e.write(e.repo, "a/d.go", "package a\n\nfunc D() int { return 4 }\n")
	e.git(e.repo, "add", "-A")
	e.git(e.repo, "commit", "-q", "-m", "third")
	e.git(e.repo, "checkout", "-q", "dev/v1")
	e.write(e.repo, ".local/bin/redcheck.sh", "#!/bin/sh\n[ \"$2\" = task/third ] && exit 1\nexit 0\n")
	code, out = e.ship("--skip", "deadcode", "--skip", "advisor", "--no-red-check", "task/third", "task/third")
	if code != 0 || !strings.Contains(out, "red check skipped for task/third") {
		t.Fatalf("--no-red-check: exit %d:\n%s", code, out)
	}
	if got := e.git(e.remote, "show", "dev/v1:a/d.go"); !strings.Contains(got, "func D()") {
		t.Errorf("the exempt branch is not in dev/v1: %q", got)
	}
}
