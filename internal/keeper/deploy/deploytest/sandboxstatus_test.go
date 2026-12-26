package deploytest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

// statusLine is the `foreman status` keeper line of the service.
func statusLine(home string, s *services.Service) string {
	for _, l := range strings.Split(deploy.StatusText(home, map[string]*services.Service{s.Name: s}, ""), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), s.Name+" ") {
			return l
		}
	}
	return ""
}

// test:status-unreadable-not-stopped (D-530): a service whose state files
// cannot be read (a sandboxed window) is never shown as 已停止 or 部署中; the
// line says it cannot confirm. Unsandboxed output is unchanged, and a service
// with no state files is still 已停止.
func TestStatusUnreadableNotStopped(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	home := t.TempDir()
	s := &services.Service{Name: "web", Way: "host", Repo: "acme/app", Build: []string{"true"}, Artifacts: []string{"bin"}, Run: []string{"./bin/web"}, Deploy: "auto"}
	if err := s.Finish(home); err != nil {
		t.Fatal(err)
	}
	testkit.Mkdir(t, filepath.Join(s.Dir, "releases", "abc"))
	if err := os.Symlink(filepath.Join(s.Dir, "releases", "abc"), filepath.Join(s.Dir, "current")); err != nil {
		t.Fatal(err)
	}
	if l := statusLine(home, s); !strings.Contains(l, "已停止") || strings.Contains(l, "无法确认") {
		t.Fatalf("no state files at all: %q", l)
	}
	start, _, ok := supervise.ProcInfo(os.Getpid())
	if !ok {
		t.Skip("ps cannot run here")
	}
	at := time.Date(2026, 12, 18, 21, 8, 0, 0, time.UTC)
	pid, _ := json.Marshal(supervise.PidFile{Pid: os.Getpid(), StartTime: start})
	rec, _ := json.Marshal(map[string]any{"time": at, "service": "web", "from": "old", "to": "abc", "result": "ok"})
	pend, _ := json.Marshal(map[string]any{"since": at, "why": "不在部署窗口", "wait": "window", "limit_seconds": 3600})
	files := map[string]string{"run/" + supervise.PidFileName: string(pid), "deploy.jsonl": string(rec) + "\n", "run/pending.json": string(pend)}
	for name, body := range files {
		testkit.WriteFile(t, filepath.Join(s.Dir, name), body)
	}
	open := statusLine(home, s)
	for _, want := range []string{"运行中", "部署等待中：不在部署窗口", "最近部署", "版本 abc"} {
		if !strings.Contains(open, want) {
			t.Fatalf("unsandboxed line lost %q: %q", want, open)
		}
	}
	for name := range files {
		p := filepath.Join(s.Dir, name)
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	}
	l := statusLine(home, s)
	if !strings.Contains(l, "无法确认（沙盒内无权限读取）") || !strings.Contains(l, "版本 abc") {
		t.Fatalf("unreadable state is not reported as unconfirmable: %q", l)
	}
	for _, bad := range []string{"已停止", "部署中", "运行中"} {
		if strings.Contains(l, bad) {
			t.Fatalf("unreadable state claims %q: %q", bad, l)
		}
	}
}
