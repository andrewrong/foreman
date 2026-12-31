package notice

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/privguard"
)

// commitAndPush commits files on the requirement branch of reqID, cut from the
// default branch of the daemon's integrate dir, and pushes it through the
// composed push gate.
func commitAndPush(t *testing.T, a *app.App, reqID string, files map[string]string) error {
	t.Helper()
	git := func(args ...string) {
		t.Helper()
		args = append([]string{"-C", a.Integ.Path, "-c", "user.name=foreman", "-c", "user.email=foreman@users.noreply.example"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("checkout", "--quiet", "--force", "-B", "foreman/"+reqID, a.Integ.Default)
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(a.Integ.Path, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "--force", name)
	}
	git("commit", "--quiet", "-m", "change")
	err := a.Integ.Push(context.Background(), reqID)
	if ref := (*privguard.Refusal)(nil); errors.As(err, &ref) {
		return errors.New(ref.Report("push"))
	}
	return err
}

func composeScripted(t *testing.T) (*app.App, string) {
	t.Helper()
	cfg, _ := PipelineConfig(t, NewScriptQueue(t), nil)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, cfg.Home
}

// TestGlobalTermsListMissingRefuses: once first setup created the owner's
// global list, losing it refuses pushes and drafts and fails OB-4 without
// recreating it; a missing project list and a comment-only global list stay
// allowed (D-662).
func TestGlobalTermsListMissingRefuses(t *testing.T) {
	t.Parallel()
	a, home := composeScripted(t)
	global := app.TermsPath(home)
	template, err := os.ReadFile(global)
	if err != nil {
		t.Fatalf("first setup did not create the global list: %v", err)
	}
	if err := os.Remove(app.ProjectTermsPath(home, "p")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	draft, err := json.Marshal(map[string]any{"schema_version": 1, "req_id": "R-p-9", "size": "s", "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 50,
		"spec": map[string]any{"title": "add Sum", "goal": "Sum adds two ints", "current": []any{}, "change": []any{"sum.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Sum(1, 2) 时，系统应当返回 3", "verify": "test", "verify_detail": "go test ./... runs TestSum", "sandbox_ok": true}}},
		"single_step": map[string]any{"goal": "add Sum", "acceptance": []any{"A1"}, "touches": []any{"sum.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	check := func() string { return strings.Join(a.Sched.Drafts().CheckDraft(context.Background(), draft), "\n") }

	if err := commitAndPush(t, a, "r1", map[string]string{"a.txt": "one\n"}); err != nil {
		t.Fatalf("comment-only global list and no project list: push refused: %v", err)
	}
	if got := check(); strings.Contains(got, "privguard") {
		t.Fatalf("comment-only global list: draft refused: %s", got)
	}

	if err := os.Remove(global); err != nil {
		t.Fatal(err)
	}
	pushErr := ""
	if err := commitAndPush(t, a, "r2", map[string]string{"a.txt": "two\n"}); err != nil {
		pushErr = err.Error()
	}
	for name, got := range map[string]string{"push": pushErr, "draft": check()} {
		if !strings.Contains(got, "global sensitive-terms list is missing") || strings.Contains(got, home) {
			t.Errorf("%s refusal does not name the missing list by role, or names its path: %q", name, got)
		}
	}
	if out, err := exec.Command("git", "-C", a.Integ.Path, "ls-remote", "--heads", "origin", "foreman/r2").Output(); err != nil || len(out) != 0 {
		t.Errorf("refused branch on the remote: %q, %v", out, err)
	}

	if _, err := a.OnboardCommand(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(global); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("onboarding recreated the lost list (err %v)", err)
	}
	if status := strings.Join(a.OnboardLines(), "\n"); !strings.Contains(status, "OB-4") || a.Onboard.Served("p") {
		t.Errorf("status does not show OB-4, or the project is served: %q", status)
	}

	if err := os.WriteFile(global, template, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := commitAndPush(t, a, "r3", map[string]string{"a.txt": "three\n"}); err != nil {
		t.Errorf("list restored: push still refused: %v", err)
	}
}

// TestPushGateFileTypes: the composed push gate lets common source files
// through and still refuses the data and binary types (D-663).
func TestPushGateFileTypes(t *testing.T) {
	t.Parallel()
	a, _ := composeScripted(t)
	src := map[string]string{"m.py": "x = 1\n", "m.rs": "fn f() {}\n", "m.swift": "let x = 1\n", "m.jsx": "const x = 1\n",
		"m.mjs": "const x = 1\n", "deps.lock": "v1\n", "info.plist": "<plist></plist>\n", "Justfile": "build:\n"}
	if err := commitAndPush(t, a, "r1", src); err != nil {
		t.Errorf("source files refused: %v", err)
	}
	for i, name := range []string{"d.xml", "d.csv", "d.tsv", "d.ipynb", "d.pdf", "d.log", "d.db"} {
		err := commitAndPush(t, a, "r"+string(rune('2'+i)), map[string]string{name: "a\n"})
		if err == nil || !strings.Contains(err.Error(), "[P3]") {
			t.Errorf("%s: not refused by type: %v", name, err)
		}
	}
}
