package launch

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// nodeFixture is a real sandbox-less run: a fake srt script, three fake `node`
// executables (the configured node dir, a project toolchain, the system PATH)
// that each print who they are, and a fake node in the node dir that, when
// given the srt script, records that it started srt and then runs the command
// after "--" like srt would.
type nodeFixture struct {
	root, nodeDir, toolDir, sysDir, srt, marker string
}

func newNodeFixture(t *testing.T) nodeFixture {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	f := nodeFixture{root: real, nodeDir: real + "/nodedir", toolDir: real + "/tool", sysDir: real + "/sys", srt: real + "/srt.js", marker: real + "/srt-ran-on"}
	for _, d := range []string{"nodedir", "tool", "sys", "repo", "run", "home"} {
		if err := os.MkdirAll(real+"/"+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeExe(t, f.toolDir+"/node", "#!/bin/sh\necho toolchain\n")
	writeExe(t, f.sysDir+"/node", "#!/bin/sh\necho system\n")
	writeExe(t, f.nodeDir+"/node", `#!/bin/sh
case "$1" in
*/srt.js)
  echo "$0" > `+f.marker+`
  shift
  while [ "$1" != -- ]; do shift; done
  shift
  exec "$@" ;;
esac
echo nodedir
`)
	writeExe(t, f.srt, "#!/usr/bin/env node\n")
	return f
}

func writeExe(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

// policy builds a policy whose base PATH is the system dir plus /usr/bin:/bin
// (for sh); withTool adds the toolchain dir the way a mise.toml pin does.
func (f nodeFixture) policy(t *testing.T, withTool, sysv bool) policy.Policy {
	t.Helper()
	in := policy.Inputs{
		SessionRepo: f.root + "/repo", RunTmp: f.root + "/run", ForemanHome: f.root + "/home",
		Path:       f.sysDir + ":/usr/bin:/bin",
		SysvIPC:    sysv,
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"},
		Families:   []policy.Family{policy.FamilyGo},
	}
	if withTool {
		in = in.WithToolchain([]string{f.toolDir}, []string{f.toolDir})
	}
	p, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f nodeFixture) launcher() Launcher {
	return Launcher{SrtPath: f.srt, NodeDir: f.nodeDir}
}

func (f nodeFixture) run(t *testing.T, p policy.Policy) string {
	t.Helper()
	var out, errb bytes.Buffer
	ex, err := f.launcher().Run(context.Background(), p, []string{"/bin/sh", "-c", "node"}, IO{Stdout: &out, Stderr: &errb})
	if err != nil || ex.Code != 0 {
		t.Fatalf("run: exit %+v err %v stderr %q", ex, err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

// D-532: the project's mise toolchain wins over sandbox.node_dir inside the sandbox.
func TestLaunchToolchainNodeBeatsNodeDir(t *testing.T) {
	f := newNodeFixture(t)
	if got := f.run(t, f.policy(t, true, false)); got != "toolchain" {
		t.Errorf("node inside the sandbox = %q, want the toolchain's", got)
	}
}

// D-532: a project without a node pin finds node_dir's node, not a system one.
func TestLaunchNodeDirBeatsSystemNodeWithoutPin(t *testing.T) {
	f := newNodeFixture(t)
	if got := f.run(t, f.policy(t, false, false)); got != "nodedir" {
		t.Errorf("node inside the sandbox = %q, want node_dir's", got)
	}
}

// D-532: srt always runs on node_dir's node, whatever the project pins and
// whatever PATH holds.
func TestLaunchSrtRunsOnNodeDirNode(t *testing.T) {
	f := newNodeFixture(t)
	for _, pin := range []bool{true, false} {
		os.Remove(f.marker)
		f.run(t, f.policy(t, pin, false))
		b, err := os.ReadFile(f.marker)
		if err != nil {
			t.Fatalf("pin=%v: srt was not started by node_dir's node: %v", pin, err)
		}
		if got := strings.TrimSpace(string(b)); got != f.nodeDir+"/node" {
			t.Errorf("pin=%v: srt ran on %q, want %q", pin, got, f.nodeDir+"/node")
		}
	}
}

// D-532: every launch path shares Launcher.spec: node_dir's node, the srt
// script, then srt's own arguments; the sysv srt build is started the same way.
func TestLaunchSrtArgvStartsWithNodeDirNode(t *testing.T) {
	f := newNodeFixture(t)
	p := f.policy(t, true, false)
	s, err := f.launcher().spec(context.Background(), p, []string{"true"}, IO{})
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{f.srt}, Command(p.SettingsPath(), []string{"true"})...)
	if s.Path != f.nodeDir+"/node" || strings.Join(s.Args, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("spec path %q args %q", s.Path, s.Args)
	}
	sv := f.root + "/srt-sysv.js"
	writeExe(t, sv, "#!/usr/bin/env node\n")
	l := f.launcher()
	l.SrtSysvPath = sv
	s, err = l.spec(context.Background(), f.policy(t, false, true), []string{"true"}, IO{})
	if err != nil || s.Path != f.nodeDir+"/node" || s.Args[0] != sv {
		t.Errorf("sysv spec %q %q err %v", s.Path, s.Args, err)
	}
}

// A pass-through launcher (no srt) runs argv as is and leaves PATH alone.
func TestLaunchPassThroughIgnoresNodeDir(t *testing.T) {
	f := newNodeFixture(t)
	s, err := (Launcher{PassThrough: true, NodeDir: f.nodeDir}).spec(context.Background(), f.policy(t, false, false), []string{"true", "x"}, IO{})
	if err != nil || s.Path != "true" || strings.Join(s.Args, " ") != "x" {
		t.Fatalf("spec %q %q err %v", s.Path, s.Args, err)
	}
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok && strings.Contains(v, f.nodeDir) {
			t.Errorf("pass-through PATH = %q", v)
		}
	}
}
