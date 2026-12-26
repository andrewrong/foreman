package deploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:keeper-status-shows-unavailable-service (D-326): a service the keeper
// published as unavailable is shown so, with the reason and the time, even
// while its process still lives.
func TestKeeperStatusShowsUnavailableService(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	m := map[string]*services.Service{"svc": s}
	pid := os.Getpid()
	start, _, _ := supervise.ProcInfo(pid)
	raw, _ := json.Marshal(supervise.PidFile{Pid: pid, StartTime: start})
	testkit.WriteFile(t, filepath.Join(s.Dir, "run", supervise.PidFileName), string(raw))
	if st := StatusText(r.home, m, ""); !strings.Contains(st, "运行中") {
		t.Fatalf("running and healthy: %s", st)
	}
	since := time.Date(2026, 12, 6, 4, 0, 0, 0, time.UTC)
	supervise.WriteState(s.Dir, supervise.State{Reason: supervise.ReasonHealth, Since: since})
	st := StatusText(r.home, m, "")
	if strings.Contains(st, "运行中") || !strings.Contains(st, "不可用：健康检查失败（自 "+since.Local().Format("01-02 15:04")+"）") {
		t.Fatalf("health failing: %s", st)
	}
	supervise.WriteState(s.Dir, supervise.State{Reason: supervise.ReasonStart, Since: since})
	st = StatusText(r.home, m, "")
	if strings.Contains(st, "运行中") || !strings.Contains(st, "不可用：启动失败（自 "+since.Local().Format("01-02 15:04")+"）") {
		t.Fatalf("start failing: %s", st)
	}
	supervise.WriteState(s.Dir, supervise.State{Reason: supervise.ReasonGaveUp, Since: since})
	st = StatusText(r.home, m, "")
	if strings.Contains(st, "运行中") || !strings.Contains(st, "崩溃过多已停止，等待 owner 处理（自 "+since.Local().Format("01-02 15:04")+"）") {
		t.Fatalf("gave up: %s", st)
	}
}
