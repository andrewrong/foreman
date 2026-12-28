package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The entry point privguard runs as its [review] command: the prompt on stdin
// reaches one tool-less, unsaved Haiku call with the model token, and stdout is
// the bare JSON (D-660).
func TestPrivacyAskCommand(t *testing.T) {
	root := t.TempDir()
	home, secretsDir, bin := filepath.Join(root, "home"), filepath.Join(root, "secrets"), filepath.Join(root, "bin")
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	const token = "model-token-value-000000000000000000"
	write(filepath.Join(secretsDir, "foreman.claude.token"), token+"\n", 0o600)
	write(filepath.Join(home, "config", "runtime.toml"), "secrets_dir = \""+secretsDir+"\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \""+bin+"/srt\"\n"+
		"node_dir = \""+bin+"\"\nread_paths = [\""+bin+"\"]\ndeny_roots = [\"/var/empty\"]\n"+
		"[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n", 0o600)
	write(filepath.Join(home, "config", "roles.toml"), leakRolesTOML, 0o600)
	write(filepath.Join(bin, "claude"), `#!/bin/sh
d=$(dirname "$0")
printf '%s\n' "$@" > "$d/args"
printf '%s' "$CLAUDE_CODE_OAUTH_TOKEN" > "$d/token"
printf '%s' "$CLAUDE_CODE_EFFORT_LEVEL" > "$d/effort"
cat > "$d/prompt"
printf '%s\n' '{"result":"`+"```"+`json\n{\"findings\":[]}\n`+"```"+`","total_cost_usd":0.5}'
`, 0o700)
	write(filepath.Join(root, "stdin"), "the prompt", 0o600)
	in, err := os.Open(filepath.Join(root, "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = in
	t.Cleanup(func() { os.Stdin = old; _ = in.Close() })
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("CLAUDE_CODE_EFFORT_LEVEL", "high") // would override the flag
	t.Setenv("FOREMAN_PRIVACY_COSTS", filepath.Join(root, "costs"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var stdout, stderr bytes.Buffer
	if code := run([]string{"privacy-ask"}, &stdout, &stderr); code != 0 || stdout.String() != `{"findings":[]}` {
		t.Fatalf("code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	args := read(filepath.Join(bin, "args"))
	for _, want := range []string{"--model\nclaude-haiku-5-5\n", "--tools\n\n", "--no-session-persistence\n", "--effort\nmedium\n"} {
		if !strings.Contains(args, want) {
			t.Errorf("claude args %q lack %q", args, want)
		}
	}
	if got := read(filepath.Join(bin, "effort")); got != "medium" {
		t.Errorf("claude got CLAUDE_CODE_EFFORT_LEVEL %q", got)
	}
	if got := read(filepath.Join(bin, "token")); got != token {
		t.Errorf("claude got token %q", got)
	}
	if got := read(filepath.Join(bin, "prompt")); got != "the prompt" {
		t.Errorf("claude got prompt %q", got)
	}
	if got := read(filepath.Join(root, "costs")); got != "{\"cost_usd\":0.5}\n" {
		t.Errorf("cost file %q", got)
	}
}
