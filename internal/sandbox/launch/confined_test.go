package launch

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

type specRunner struct{ spec Spec }

func (r *specRunner) Start(_ context.Context, s Spec) (Process, error) {
	r.spec = s
	return &skipProc{}, nil
}

// A confined start is srt on node_dir's node with the settings file, in the
// scratch directory, with the confinement's environment alone; on darwin the
// profile also refuses live ports, the keychain program and the keychain
// service. Without srt nothing starts.
// test:confined-start-is-sandboxed (D-711)
func TestConfinedStartIsSandboxed(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home, scratch, prog := filepath.Join(root, "h"), filepath.Join(root, "s"), filepath.Join(root, "p")
	os.MkdirAll(home, 0o700)
	os.MkdirAll(scratch, 0o700)
	os.WriteFile(prog, nil, 0o755)
	c := policy.Confined{Program: prog, Home: home, Scratch: scratch, Hosts: []string{"example.com"}}
	r := &specRunner{}
	l := Launcher{SrtPath: "/opt/srt", NodeDir: "/opt/node", Runner: r,
		Listening: func(context.Context) ([]int, error) { return []int{5432}, nil }}
	t.Setenv("CANARY_TOKEN", "leak")
	if _, err := l.Confined(context.Background(), c, []string{"-p", ""}, IO{}); err != nil {
		t.Fatal(err)
	}
	s := r.spec
	i := slices.Index(s.Args, "/opt/srt")
	if s.Path != "/opt/node/node" || i < 0 || !slices.Equal(s.Args[i+1:], []string{"--settings", filepath.Join(scratch, "srt-settings.json"), "--", prog, "-p", ""}) {
		t.Fatalf("argv %s %q", s.Path, s.Args)
	}
	if s.Dir != c.Tmp() || strings.Contains(strings.Join(s.Env, " "), "CANARY") || !slices.Contains(s.Env, "HOME="+home) {
		t.Errorf("dir %s env %q", s.Dir, s.Env)
	}
	if raw, err := os.ReadFile(filepath.Join(scratch, "srt-settings.json")); err != nil || !strings.Contains(string(raw), `"denyRead"`) {
		t.Errorf("settings %q %v", raw, err)
	}
	if runtime.GOOS == "darwin" {
		src, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(s.Args[1], "data:text/javascript;base64,"))
		for _, want := range []string{"localhost:5432", "deny process-exec", "/usr/bin/security", "com.apple.SecurityServer", "com.apple.securityd.xpc"} {
			if !strings.Contains(string(src), want) {
				t.Errorf("profile lines lack %q", want)
			}
		}
	}
	if _, err := (Launcher{Runner: r, PassThrough: true}).Confined(context.Background(), c, nil, IO{}); err == nil {
		t.Error("started without srt")
	}
}
