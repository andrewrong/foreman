package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:ship-gate-tmp-root (D-499): with a temp root configured, the dead-code
// base worktree is created under it and every gate command gets its own
// TMPDIR and GOTMPDIR inside it (removed when the command ends), so go's
// compile intermediates and test temp files stay off the system disk. Without
// one the environment is left alone.
func TestShipGateTmpRoot(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/t", "t", map[string]string{"a/t.go": "package a\n\nfunc T() int { return 4 }\n"})
	r.merge(in)
	root := t.TempDir()
	record := filepath.Join(t.TempDir(), "seen")
	bin := filepath.Join(t.TempDir(), "deadcode")
	script := "#!/bin/sh\necho \"$(pwd)|$TMPDIR|$GOTMPDIR\" >> " + record + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r.g.Config.DeadcodeBin = bin
	r.g.Config.TmpRoot = root
	if err := r.g.dead(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("deadcode ran %d times, want base and head:\n%s", len(lines), b)
	}
	base := strings.Split(lines[0], "|")
	real, _ := filepath.EvalSymlinks(root) // pwd prints the resolved path
	if filepath.Dir(filepath.Dir(base[0])) != real || !strings.HasPrefix(filepath.Base(filepath.Dir(base[0])), "deadgate.") {
		t.Errorf("base worktree %s is not <root>/deadgate.*/base under %s", base[0], real)
	}
	for _, l := range lines {
		f := strings.Split(l, "|")
		if f[1] == "" || f[1] != f[2] || filepath.Dir(f[1]) != root {
			t.Errorf("TMPDIR %q / GOTMPDIR %q: want one directory directly under %s", f[1], f[2], root)
		}
		if _, err := os.Stat(f[1]); !os.IsNotExist(err) {
			t.Errorf("the command's temp dir %s was left behind", f[1])
		}
	}
	if left, _ := os.ReadDir(root); len(left) != 0 {
		t.Errorf("temp root not empty after the gate: %v", left)
	}

	r.g.Config.TmpRoot = ""
	out, err := r.g.sh(context.Background(), r.dir, nil, "sh", "-c", "echo \"[$GOTMPDIR]\"")
	if want := "[" + os.Getenv("GOTMPDIR") + "]"; err != nil || strings.TrimSpace(out) != want {
		t.Errorf("without a temp root the child env is untouched: %q, want %q (%v)", out, want, err)
	}
}

// test:ship-gate-exports-tmp-root (D-529): every gate command (go test of the
// project among them) gets FOREMAN_TMP_ROOT set to the configured root, so the
// project's short-path test directories (fm*, fmw*, run TMPDIRs) are made on
// the RAM disk and not in /tmp. A root that is not a directory now (an
// unmounted RAM disk) is dropped: the command still runs, with the
// environment untouched, instead of failing the ship.
func TestShipGateExportsTmpRoot(t *testing.T) {
	r := newRepo(t)
	t.Setenv("FOREMAN_TMP_ROOT", "")
	root := t.TempDir()
	r.g.Config.TmpRoot = root
	out, err := r.g.sh(context.Background(), r.dir, nil, "sh", "-c", "echo \"[$FOREMAN_TMP_ROOT]\"")
	if want := "[" + root + "]"; err != nil || strings.TrimSpace(out) != want {
		t.Errorf("FOREMAN_TMP_ROOT in a gate command = %q, want %q (%v)", out, want, err)
	}

	r.g.Config.TmpRoot = filepath.Join(root, "unmounted")
	out, err = r.g.sh(context.Background(), r.dir, nil, "sh", "-c", "echo \"[$FOREMAN_TMP_ROOT][$TMPDIR]\"")
	if err != nil {
		t.Fatalf("a missing tmp_root must not fail the gate command: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(out); got != "["+"]["+os.Getenv("TMPDIR")+"]" {
		t.Errorf("missing root: command env = %q, want FOREMAN_TMP_ROOT empty and TMPDIR untouched", got)
	}
}

// test:ship-gate-removes-read-only-tmp (D-601): a gate command that leaves a
// read-only tree (a Go module cache) in its TMPDIR does not leave the fg.*
// directory behind: the directory is made writable before it is removed.
func TestShipGateRemovesReadOnlyTmp(t *testing.T) {
	r := newRepo(t)
	root := t.TempDir()
	r.g.Config.TmpRoot = root
	script := "mkdir -p \"$TMPDIR/mod/x\" && echo v > \"$TMPDIR/mod/x/f\" && chmod 0400 \"$TMPDIR/mod/x/f\" && chmod 0500 \"$TMPDIR/mod/x\" \"$TMPDIR/mod\""
	if _, err := r.g.sh(context.Background(), r.dir, nil, "sh", "-c", script); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(root); len(left) != 0 {
		t.Errorf("gate scratch left behind: %v", left)
	}
}
