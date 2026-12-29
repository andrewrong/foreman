package failure

import (
	"strings"
	"testing"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// A command killed by the system (exit 137/143/247, -9) is not "the project's
// own tests failed": the line names the command and says it was killed. The
// classification is unchanged: the project stays open (D-546).
// test:preflight-line-names-killed-command (D-546)
func TestPreflightLineNamesKilledCommand(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"137", "143", "247", "-9"} {
		r := newPreflightRig(t)
		r.verdict = stagecheck.Health{Command: []string{"uv", "run", "--frozen", "ruff", "check", "."},
			LogTail: "command: uv run --frozen ruff check . (exit " + code + ")\nKilled\n"}
		r.tick()
		got := strings.Join(r.h.PreflightLines(), "\n")
		if !strings.Contains(got, "uv run --frozen ruff check .") || !strings.Contains(got, "被系统杀掉") || strings.Contains(got, "项目自己的测试未通过") {
			t.Errorf("exit %s: %q", code, got)
		}
		if !r.h.Open() {
			t.Errorf("exit %s: the display change closed the code gate", code)
		}
	}
	r := newPreflightRig(t)
	r.verdict = stagecheck.Health{Command: []string{"go", "test"}, LogTail: "command: go test (exit 1)\n--- FAIL: TestX\n"}
	r.tick()
	if got := strings.Join(r.h.PreflightLines(), "\n"); !strings.Contains(got, "项目自己的测试未通过") || strings.Contains(got, "杀掉") {
		t.Errorf("an ordinary test failure: %q", got)
	}
}
