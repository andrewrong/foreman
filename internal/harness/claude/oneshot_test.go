package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeClaude installs a "claude" executable on PATH that records its argv,
// stdin and the advisor-disable env var, then prints out on stdout.
func fakeClaude(t *testing.T, out string, exit int) (argv, stdin string) {
	t.Helper()
	dir := t.TempDir()
	argv, stdin = filepath.Join(dir, "argv"), filepath.Join(dir, "stdin")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" >" + argv + "\n" +
		"cat >" + stdin + "\n" +
		"printf '%s' \"$CLAUDE_CODE_DISABLE_ADVISOR_TOOL\" >" + argv + ".env\n" +
		"cat <<'EOF'\n" + out + "\nEOF\n" +
		"exit " + string(rune('0'+exit)) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argv, stdin
}

// test:harness-oneshot (D-267): Oneshot runs claude with no tools, no settings
// and no MCP, feeds the prompt on stdin, and returns the reply text and cost.
func TestHarnessOneshot(t *testing.T) {
	argv, stdin := fakeClaude(t, `{"result":"VERDICT: PASS","total_cost_usd":0.01,"usage":{"input_tokens":5,"output_tokens":7}}`, 0)
	res, err := Consult{}.Oneshot(context.Background(), OneshotSpec{Model: "opus", System: "be brief", Prompt: "review this diff"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "VERDICT: PASS" || res.CostUSD != 0.01 || res.InputTokens != 5 || res.OutputTokens != 7 {
		t.Fatalf("result = %+v", res)
	}
	// The exact argv: a caller that sets no effort passes no --effort (D-661).
	gotArgs, _ := os.ReadFile(argv)
	want := "-p\n--model\nopus\n--setting-sources\n\n--strict-mcp-config\n--disable-slash-commands\n--tools\n\n--output-format\njson\n--system-prompt\nbe brief\n"
	if string(gotArgs) != want {
		t.Errorf("argv = %q, want %q", gotArgs, want)
	}
	if in, _ := os.ReadFile(stdin); strings.TrimSpace(string(in)) != "review this diff" {
		t.Errorf("stdin = %q", in)
	}
	if env, _ := os.ReadFile(argv + ".env"); string(env) != "1" {
		t.Errorf("CLAUDE_CODE_DISABLE_ADVISOR_TOOL = %q, want 1", env)
	}
}

// test:harness-oneshot-failure (D-267): a failing claude is an error, not an
// empty verdict, so the caller can tell infrastructure failure from BLOCK.
func TestHarnessOneshotFailure(t *testing.T) {
	fakeClaude(t, `boom`, 3)
	if res, err := (Consult{}).Oneshot(context.Background(), OneshotSpec{Model: "opus", Prompt: "x"}); err == nil {
		t.Fatalf("want error, got %+v", res)
	}
}

// test:model-map-reaches-oneshot-env (D-582): a consult (the ship advisor)
// runs claude with the alias mapping in its environment.
func TestModelMapReachesOneshotEnv(t *testing.T) {
	argv, _ := fakeClaude(t, `{"result":"ok","total_cost_usd":0,"usage":{"input_tokens":1,"output_tokens":1}}`, 0)
	// the fake claude copies the variable into a file next to argv
	script := "#!/bin/sh\nprintf '%s' \"$ANTHROPIC_DEFAULT_OPUS_MODEL\" >" + argv + ".opus\necho '{\"result\":\"ok\"}'\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(argv), "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := Consult{Env: map[string]string{"ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-5-6"}}
	if _, err := c.Oneshot(context.Background(), OneshotSpec{Model: "opus", Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(argv + ".opus")
	if err != nil || string(got) != "claude-opus-5-6" {
		t.Fatalf("claude saw opus mapping %q (err %v), want claude-opus-5-6", got, err)
	}
}
