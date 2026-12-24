package devcmd_test

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// test:verify-cli-passes-flags (D-469): `foreman verify` and `foreman hook`
// parse the command line and hand it, with standard input for the hook, to
// internal/ops/verify and internal/ops/hook, whose behaviour is tested there.
func TestVerifyCliPassesFlags(t *testing.T) {
	do := func(args ...string) (int, string) {
		var out, errb bytes.Buffer
		code := run(args, &out, &errb)
		return code, out.String() + errb.String()
	}
	if code, out := do("verify", "--nope"); code != 2 || !strings.Contains(out, "usage: foreman verify") {
		t.Errorf("unknown flag: code %d, %q", code, out)
	}
	if code, out := do("verify", "extra"); code != 2 || !strings.Contains(out, "usage: foreman verify") {
		t.Errorf("stray argument: code %d, %q", code, out)
	}
	if code, out := do("hook", "post-commit"); code != 2 || !strings.Contains(out, "usage: foreman hook pre-commit") {
		t.Errorf("unknown hook: code %d, %q", code, out)
	}

	// --dir reaches verify: a directory that is no repository is verify's own error.
	if code, out := do("verify", "--plan", "--dir", t.TempDir()); code == 0 || out == "" {
		t.Errorf("--dir outside a repository: code %d, %q", code, out)
	}

	// The hook judges the Claude Code payload read from standard input.
	in, err := os.CreateTemp(t.TempDir(), "hook-in")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := in.WriteString(`{"tool_name":"Bash","cwd":"` + t.TempDir() + `","tool_input":{"command":"git status"}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	saved := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = saved }()
	if code, out := do("hook", "pre-commit"); code != 0 {
		t.Errorf("a command that is no commit was blocked: code %d, %q", code, out)
	}
}
