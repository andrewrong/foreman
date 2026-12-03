package check

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// test:l0-script-runs-in-real-sandbox (D-222 ⑥): the L0 script calls the
// foreman binary of a release directory that lies under a deny root, as it does
// on a deployed host. Without the directory in the read allowlist the sandbox
// cannot read it; with the directory in HarnessPaths it can, and the script
// runs the commands through the binary and writes a passing state. It skips without srt, like the other real-sandbox tests (FOREMAN_TEST_SRT,
// FOREMAN_TEST_NODE_DIR).
func TestL0ScriptRunsInRealSandbox(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	// srt's unix socket lives in the run dir: keep the paths short.
	d, err := os.MkdirTemp("/tmp", "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	root, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "data")
	binDir := filepath.Join(data, "releases/abc/bin")
	session := filepath.Join(data, "h/s")
	runDir := filepath.Join(data, "h/r")
	owner := filepath.Join(root, "owner")
	for _, p := range []string{binDir, session, runDir, owner, filepath.Join(data, "h/db")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(binDir, "foreman")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/andrewrong/foreman/cmd/foreman").CombinedOutput(); err != nil {
		t.Fatalf("build foreman: %v\n%s", err, out)
	}
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", session, "-c", "user.name=t", "-c", "user.email=t@users.noreply.example", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(session, "a.txt"), []byte("a"), 0o644)
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	git("update-ref", "refs/foreman/default", "HEAD")
	os.WriteFile(filepath.Join(session, "b.txt"), []byte("b"), 0o644)
	git("add", "-A")
	git("commit", "-q", "-m", "work")

	lr, err := launch.Launcher{SrtPath: srt, NodeDir: node}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	script, err := WriteScript(ScriptRequest{Repo: session, RunDir: runDir, BaseRef: "refs/foreman/default", Commands: [][]string{{"true"}}}, bin)
	if err != nil {
		t.Fatal(err)
	}
	run := func(harness []string, argv []string) (code int, state L0State, out string) {
		t.Helper()
		os.Remove(filepath.Join(runDir, L0StateFile))
		pol, err := policy.New(policy.Inputs{
			SessionRepo:  session,
			RunTmp:       runDir,
			OwnerHome:    owner,
			DenyWrite:    []string{filepath.Join(data, "h/db")},
			DenyRoots:    []string{data},
			HarnessPaths: harness,
			SessionGit:   policy.SessionGit{Name: "Session", Email: "s@users.noreply.example", DefaultBranch: "main"},
			Path:         "/usr/bin:/bin",
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
		defer cancel()
		var o bytes.Buffer
		ex, err := lr.Run(ctx, pol, argv, launch.IO{Stdout: &o, Stderr: &o})
		if err != nil {
			t.Fatalf("launch: %v", err)
		}
		if b, err := os.ReadFile(filepath.Join(runDir, L0StateFile)); err == nil {
			_ = json.Unmarshal(b, &state)
		}
		return ex.Code, state, o.String()
	}

	// The directory is under a deny root: not readable without the allowance.
	// Whether exec alone still works is the host's business (macOS seatbelt
	// execs a denied-read file, bubblewrap does not), so it is not asserted.
	probe := []string{"/bin/sh", "-c", "cat " + bin + " >/dev/null && ls " + binDir + " >/dev/null"}
	if code, _, out := run(nil, probe); code == 0 {
		t.Errorf("release dir readable without the allowance: %s", out)
	}
	if code, _, out := run([]string{binDir}, probe); code != 0 {
		t.Errorf("release dir not readable with the allowance: exit %d\n%s", code, out)
	}
	code, st, out := run([]string{binDir}, []string{"/bin/sh", script})
	if code != 0 || !st.Pass || st.Unavailable != "" || !strings.Contains(out, "all 1 command(s) passed") {
		t.Errorf("script with the allowance: exit %d, state %+v\n%s", code, st, out)
	}
}
