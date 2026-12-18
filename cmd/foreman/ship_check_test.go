package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:ship-check-command (D-519): `foreman ship --check` from a linked worktree
// checks the worktree's own branch (no branch argument) merged with --with
// branches, using the main checkout's local tools (red check), reports a verdict
// per gate, and writes nothing to the remote, CI or deploy.
func TestShipCheckCommand(t *testing.T) {
	e := newShipEnv(t)
	e.git(e.repo, "checkout", "-q", "-b", "task/other", "dev/v1")
	e.write(e.repo, "a/c.go", "package a\n\nfunc C() int { return 3 }\n")
	e.git(e.repo, "add", "-A")
	e.git(e.repo, "commit", "-q", "-m", "other")
	e.git(e.repo, "checkout", "-q", "dev/v1")
	e.write(e.repo, ".local/bin/redcheck.sh", "#!/bin/sh\nexit 0\n")
	_ = os.Chmod(filepath.Join(e.repo, ".local", "bin", "redcheck.sh"), 0o755)
	wt := filepath.Join(shortHome(t), "wt")
	e.git(e.repo, "worktree", "add", "-q", wt, "task/feature")
	remoteBefore := e.git(e.remote, "for-each-ref")
	var o, er bytes.Buffer
	code := run([]string{"ship", "--dir", wt, "--check", "--skip", "deadcode", "--skip", "advisor", "--with", "task/other"}, &o, &er)
	out := o.String() + er.String()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{"merged task/feature", "merged task/other", "gate red: PASS", "gate merge: PASS",
		"gate fast: PASS", "gate slow: PASS", "check OK"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "would push") || strings.Contains(out, "FAIL") {
		t.Errorf("unexpected: %s", out)
	}
	if got := e.git(e.remote, "for-each-ref"); got != remoteBefore {
		t.Errorf("check changed the remote:\n%s\n->\n%s", remoteBefore, got)
	}
	if e.deployReqs != 0 {
		t.Error("check queued a deploy")
	}
}
