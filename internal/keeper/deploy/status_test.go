package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// line is the status line of service name.
func line(st, name string) string {
	for _, l := range strings.Split(st, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), name+" ") {
			return l
		}
	}
	return ""
}

// test:status-shows-manual-wait (D-215): while the owner's `foreman deploy`
// waits for a busy service, `foreman status` says so and why; once the deploy
// is over the line is gone.
func TestStatusShowsManualWait(t *testing.T) {
	t.Parallel()
	r, s := busyRig(t, "sh", "-c", "exit 75")
	k, _ := newKeeper(r, s)
	m := map[string]*services.Service{s.Name: s}
	var during []string
	r.dep.Wait = func(_ context.Context, d time.Duration) error {
		during = append(during, StatusText(r.home, m, ""))
		r.clk.Advance(d)
		return nil
	}
	head := r.commit("ok")
	if err := Enqueue(r.home, Request{Service: s.Name, Manual: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != head || len(during) == 0 {
		t.Fatalf("manual deploy did not wait and finish (current %q, %d waits)", CurrentSHA(s), len(during))
	}
	if l := line(during[0], s.Name); !strings.Contains(l, "手动部署") || !strings.Contains(l, "等待中：等空闲（已等") {
		t.Fatalf("a waiting manual deploy is not in status: %q", l)
	}
	if l := line(StatusText(r.home, m, ""), s.Name); strings.Contains(l, "等待中") || strings.Contains(l, "进行中") {
		t.Fatalf("status still shows the finished deploy as waiting: %q", l)
	}
}

// test:status-clears-wait-when-deployed (D-215): a service that went live
// is not shown as "部署等待中" while a later service of the same batch is still
// deploying, and a switched but not yet recorded deploy is shown as running.
func TestStatusClearsWaitWhenDeployed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a, b := r.service("a", nil), r.service("b", nil)
	k, _ := newKeeper(r, a, b)
	m := map[string]*services.Service{"a": a, "b": b}
	savePending(a, &pending{since: r.clk.Now(), limit: RetryFor, why: "CI 未通过或未完成（pending）"})
	var mid string
	r.dep.Wait = func(_ context.Context, d time.Duration) error {
		if mid == "" && CurrentSHA(b) != "" { // b is switched and settling; a is live and recorded
			mid = StatusText(r.home, m, "")
		}
		r.clk.Advance(d)
		return nil
	}
	head := r.commit("ok")
	if err := Enqueue(r.home, Request{ID: "m1", Repo: "acme/app", Files: []string{"app.sh"}}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(a) != head || CurrentSHA(b) != head || mid == "" {
		t.Fatalf("batch not deployed: %q %q", CurrentSHA(a), CurrentSHA(b))
	}
	if l := line(mid, "a"); strings.Contains(l, "部署等待中") || !strings.Contains(l, "最近部署") {
		t.Fatalf("a deployed service is still shown as waiting: %q", l)
	}
	if l := line(mid, "b"); !strings.Contains(l, "未部署") && !strings.Contains(l, "部署中") {
		t.Fatalf("a switched but unrecorded deploy is not shown as running: %q", l)
	}
	if st := StatusText(r.home, m, ""); strings.Contains(st, "等待中") || strings.Contains(st, "进行中") {
		t.Fatalf("status after the batch: %q", st)
	}
}

// test:status-shows-check-problem (D-480): a service with an active checker
// problem shows it on its status line, and only that service does.
func TestStatusShowsCheckProblem(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	m, err := services.Parse(home, "[services.sick]\nway = \"external\"\nrun = [\"/bin/sick\"]\n[services.well]\nway = \"external\"\nrun = [\"/bin/well\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 3, 4, 5, 6, 0, 0, time.Local)
	supervise.WriteChecks(m["sick"].Dir, supervise.CheckState{Problems: map[string]supervise.CheckProblem{
		"health_fail": {Since: since, Detail: "健康检查已连续失败 3 次"}}})
	st := StatusText(home, m, "")
	if l, want := line(st, "sick"), "；检查问题：健康检查已连续失败 3 次（自 03-04 05:06）"; !strings.HasSuffix(l, want) {
		t.Fatalf("sick line %q lacks %q", l, want)
	}
	if l := line(st, "well"); strings.Contains(l, "检查问题") {
		t.Fatalf("well line %q", l)
	}
}
