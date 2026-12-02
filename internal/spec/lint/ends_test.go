package lint

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func cleanGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

func entry(id, ending string) string {
	return "\n  - id: " + id + "\n    date: 2026-12-02\n    statement: \"s " + id + "\"\n    enforced_by: \"test:t-" + strings.ToLower(id) + "\"\n    status: active\n" + ending
}

func endFindings(body string) []Finding {
	return checkDecisionEnds([]specFile{{rel: decisionsFile, raw: []byte(body)}})
}

func TestDecisionEndMarkerRule(t *testing.T) {
	head := "decisions:\n" + entry("D-001", "") + entry("D-202", "")
	if got := endFindings(head + entry("D-203", "    # end D-203\n")); len(got) != 0 {
		t.Fatalf("well-formed entry flagged: %v", got)
	}
	if got := endFindings(head + entry("D-203", "")); len(got) != 1 {
		t.Fatalf("entry without marker: want 1 finding, got %v", got)
	}
	mixed := head + entry("D-203", "    # end D-204\n")
	if got := endFindings(mixed); len(got) != 2 {
		t.Fatalf("marker naming another id: want 2 findings, got %v", got)
	}
}

// The real merge path: two branches each append a decision to the same file; git merges them with
// the .gitattributes of this repository and the result still passes the end-marker rule and
// parses, with both entries whole.
func TestDecisionsUnionMerge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	attrs, err := os.ReadFile("../../../.gitattributes")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = dir
		// A git hook exports GIT_DIR and GIT_INDEX_FILE; without this the test would act on the
		// repository that runs the hook instead of the scratch one.
		cmd.Env = append(cleanGitEnv(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	file := filepath.Join(dir, "spec", "decisions.yaml")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	appendTo := func(s string) {
		t.Helper()
		b, _ := os.ReadFile(file)
		write(string(b) + s)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), attrs, 0o644); err != nil {
		t.Fatal(err)
	}
	base := "decisions:\n" + entry("D-001", "") + entry("D-202", "")
	run("init", "-q", "-b", "base")
	write(base)
	run("add", "-A")
	run("commit", "-q", "-m", "base")
	for _, id := range []string{"D-901", "D-902"} {
		run("checkout", "-q", "-B", "b"+id, "base")
		appendTo(entry(id, "    # end "+id+"\n"))
		run("commit", "-q", "-am", id)
	}
	run("merge", "-q", "-m", "merge", "bD-901")
	merged, _ := os.ReadFile(file)
	if got := endFindings(string(merged)); len(got) != 0 {
		t.Fatalf("merge result breaks the end-marker rule: %v\n%s", got, merged)
	}
	for _, id := range []string{"D-901", "D-902"} {
		if strings.Count(string(merged), "  - id: "+id+"\n") != 1 || strings.Count(string(merged), "# end "+id+"\n") != 1 {
			t.Fatalf("%s not whole in merge result:\n%s", id, merged)
		}
	}
	// Each entry keeps its own status line.
	if n := strings.Count(string(merged), "status: active\n"); n != 4 {
		t.Fatalf("want 4 status lines, got %d:\n%s", n, merged)
	}
}
