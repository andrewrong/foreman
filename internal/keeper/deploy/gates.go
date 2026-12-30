package deploy

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// WindowRetryFor is how long an automatic deploy keeps waiting for its
// deploy_window to open: a bit more than a day.
const WindowRetryFor = 26 * time.Hour

// changedFiles lists the files that differ between the live commit from and
// the target to, in the build workspace. known is false when it cannot be
// told (nothing live yet, or from is not a commit the workspace has): callers
// then assume the worst, that everything changed.
func (d *Deployer) changedFiles(ctx context.Context, repo, from, to string) (files []string, known bool) {
	if from == "" || from == to {
		return nil, from == to
	}
	return diffFiles(ctx, d.workspaceDir(repo), from, to)
}

// diffFiles is changedFiles over a workspace directory (also used by status).
func diffFiles(ctx context.Context, dir, from, to string) ([]string, bool) {
	if _, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", from+"^{commit}"); err != nil {
		return nil, false
	}
	// Every changed path, as it is: both ends of a rename, a submodule move
	// whatever its "ignore" says, no quoting of non-ASCII names (D-701).
	out, err := git(ctx, dir, "diff", "--name-only", "-z", "--no-renames", "--ignore-submodules=none", from, to)
	if err != nil {
		return nil, false
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), true
}

// The waits of an automatic deploy that are not the Gate's own (CI, "").
const (
	waitWindow = "window"
	waitBusy   = "busy"
)

// deferred is the outcome of an automatic deploy that must wait: it is
// skipped, and the keeper tries it again every RetryEvery for retryFor. A busy
// wait has no such limit (pass 0): busy_max lets it deploy (D-370).
func deferred(res Result, wait string, retryFor time.Duration, format string, a ...any) Result {
	res.Result, res.Retry, res.Wait, res.RetryFor = ResultSkipped, true, wait, retryFor
	res.Detail = fmt.Sprintf(format, a...)
	return res
}

// notAffected reports why an automatic deploy of to is not needed: no file
// since the live version is one of the service's deploy_paths.
func (d *Deployer) notAffected(ctx context.Context, s *services.Service, from, to string) string {
	if from == "" || from == to || len(s.DeployPaths) == 0 {
		return ""
	}
	if files, known := d.changedFiles(ctx, s.Repo, from, to); known && !s.Affected(files) {
		return "自上线版本以来没有改动涉及该服务"
	}
	return ""
}

// outsideWindow is the Result of an automatic deploy that has to wait for the
// service's deploy_window; ok is false when it is inside the window.
func (d *Deployer) outsideWindow(s *services.Service, res Result) (Result, bool) {
	now := d.Clock.Now()
	if s.InWindow(now) {
		return res, false
	}
	return deferred(res, waitWindow, WindowRetryFor, "不在部署窗口（%s）", s.WindowText(now)), true
}

// busyDefer is the Result of an automatic deploy of a busy service: it does
// not wait inside the keeper's loop (other services must go on being watched,
// foremand among them) but is asked again later. After busy_max of waiting it
// goes on (D-213). A manual deploy is the owner's own command and waits here.
func (d *Deployer) busyDefer(ctx context.Context, s *services.Service, res Result) (Result, bool, error) {
	if s.Lifecycle != "" || len(s.BusyCheck) == 0 {
		return res, false, nil
	}
	busy, why, _ := d.busyNow(ctx, s)
	if !busy {
		return res, false, nil
	}
	return deferred(res, waitBusy, 0, "服务正忙（busy_check）：%s", why), true, nil
}

// foreignProcess says why a switch must not start the service: nothing of
// keeper's runs it, yet something already answers on its health address (crew
// during the hand-over, or a second copy). Two instances of a service that
// holds a port, a socket or a broker session would collide.
func (d *Deployer) foreignProcess(ctx context.Context, s *services.Service) string {
	if !s.Exclusive || s.Health == "" || d.up(s) || !supervise.Answers(ctx, s.Health) {
		return ""
	}
	return "服务的健康地址 " + s.Health + " 已有进程在应答，但不是 keeper 看护的；请先停止它（crew 交接未完成？），否则两个实例会抢端口与会话"
}

// stopGrace is how long Stop waits after SIGTERM: the service's stop_grace,
// else the Deployer's, else the supervisor's default.
func (d *Deployer) stopGrace(s *services.Service) time.Duration {
	switch {
	case s.StopGrace > 0:
		return s.StopGrace
	case d.StopGrace > 0:
		return d.StopGrace
	}
	return supervise.StopGrace
}

// expand replaces {sha} in argv by the commit being deployed and {workspace}
// by the build workspace (a git clone that has the commit).
func expand(argv []string, sha, workspace string) []string {
	out := slices.Clone(argv)
	for i, a := range out {
		out[i] = strings.NewReplacer("{sha}", sha, "{workspace}", workspace).Replace(a)
	}
	return out
}

// The temporary gates of an automatic deploy (D-625): each opens on its own, so
// the refused deploy is kept and tried again (waitGate) instead of forgotten.
const (
	waitGate     = "gate"
	gateCap      = "cap"
	gateCooldown = "cooldown"
	gateInterval = "interval"
	// GateRetryFor bounds the wait for one of them: the longest is the cooldown.
	GateRetryFor = 3 * time.Hour
)

// refused is why an automatic deploy may not start now. kind is "" for a
// permanent refusal; else until is when the gate opens.
type refused struct {
	why, kind string
	until     time.Time
}

// refusal checks the owner's stop marker, the cooldown after a failure, the
// hourly cap and the minimum interval; manual bypasses all of them.
func (d *Deployer) refusal(s *services.Service, manual bool) (refused, bool) {
	if manual {
		return refused{}, false
	}
	if Spec(s).OwnerStopped() {
		return refused{why: "服务由 owner 停止，不自动部署"}, true
	}
	now := d.Clock.Now()
	if until := d.cooldown[s.Name]; now.Before(until) {
		return refused{why: "上次部署失败，冷却到 " + until.Local().Format("15:04"), kind: gateCooldown, until: until}, true
	}
	var recent, auto []time.Time
	for _, r := range Records(s) {
		if r.Time.After(now.Add(-time.Hour)) {
			recent = append(recent, r.Time)
		}
		if !r.Manual && r.Result == ResultOK && r.Time.After(now.Add(-MinInterval)) { // a failure has its own retry schedule (D-415)
			auto = append(auto, r.Time)
		}
	}
	if len(recent) >= MaxPerHour {
		slices.SortFunc(recent, time.Time.Compare)
		until := recent[len(recent)-MaxPerHour].Add(time.Hour) // the slot that frees first
		return refused{why: fmt.Sprintf("每小时最多 %d 次部署", MaxPerHour), kind: gateCap, until: until}, true
	}
	if len(auto) > 0 {
		until := slices.MaxFunc(auto, time.Time.Compare).Add(MinInterval)
		return refused{why: fmt.Sprintf("距上次自动部署不足最小间隔 %s（合批）", MinInterval), kind: gateInterval, until: until}, true
	}
	return refused{}, false
}

// deferGate is the Result of a deploy refused by a temporary gate: skipped, but
// asked again every RetryEvery until the gate opens (D-625).
func (d *Deployer) deferGate(res Result, g refused) Result {
	res = deferred(res, waitGate, GateRetryFor, "%s，预计 %s 后重试", g.why, g.until.Local().Format("15:04"))
	res.Gate = g.kind
	return res
}
