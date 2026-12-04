package deploy

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// DrainMax is how long keeper lets a service drain before it switches anyway
// (keeper.yaml deploy.drain.max, D-255). A current service ends its own drain
// after a grace of 10 minutes; this is the bound for one that does not.
const DrainMax = 20 * time.Minute

// drainSlack is added to DrainMax for the ttl keeper asks a service to hold
// its drain for: the service lifts it itself if keeper never comes back.
const drainSlack = 15 * time.Minute

// DrainState is the answer of GET <lifecycle>/drain (keeper.yaml lifecycle).
// Draining false means the service is not draining (it may have restarted and
// lost the state); Ready means it is draining and may be replaced now.
// WaitingOn is for the owner; keeper does not interpret it.
type DrainState struct {
	Draining  bool     `json:"draining"`
	Ready     bool     `json:"ready"`
	WaitingOn []string `json:"waiting_on,omitempty"`
}

// lifecycleDo calls method on s.Lifecycle+path (supervise.Call).
func lifecycleDo(ctx context.Context, s *services.Service, method, path string, body, out any) error {
	return supervise.Call(ctx, method, s.Lifecycle+path, body, out)
}

func (d *Deployer) up(s *services.Service) bool {
	_, up := d.Sup.Running(s.Name)
	return up
}

// idleBefore waits for no running work before a step that needs it. A service
// with a lifecycle does not wait here: its checkout, build and selfcheck run
// while it works, and only the switch waits (finalWait).
func (d *Deployer) idleBefore(ctx context.Context, s *services.Service) error {
	if s.Lifecycle != "" {
		return nil
	}
	return d.waitIdle(ctx, s)
}

// finalWait is the wait right before the switch. A service with a lifecycle is
// drained: keeper sends drain and asks once whether it is ready; when it is
// not, the returned drainJob is for the caller to park (D-292) and Advance
// asks again on each poll, so the keeper loop is never held. drained is set
// once drain was sent, so the caller resumes. Others are asked by busy_check.
func (d *Deployer) finalWait(ctx context.Context, s *services.Service, drained *bool, manual bool) (*drainJob, error) {
	if s.Lifecycle == "" {
		if !manual {
			return nil, nil // busyDefer just asked; an automatic deploy never blocks the keeper loop
		}
		return nil, d.waitIdle(ctx, s)
	}
	now := d.Clock.Now()
	job := &drainJob{s: s, manual: manual, what: d.busyWhat, start: now, deadline: now.Add(DrainMax)}
	*drained = true
	if err := d.sendDrain(ctx, s); err != nil && !d.up(s) {
		return nil, nil // nothing runs, nothing to drain
	}
	if d.drainReady(ctx, job) {
		return nil, nil
	}
	return job, nil
}

// sendDrain asks s to drain and to hold it for DrainMax plus a slack: the
// service lifts the drain itself if keeper never comes back.
func (d *Deployer) sendDrain(ctx context.Context, s *services.Service) error {
	ttl := int((DrainMax + drainSlack) / time.Second)
	return lifecycleDo(ctx, s, http.MethodPost, "/drain", map[string]int{"ttl_seconds": ttl}, nil)
}

// drainReady asks once whether job's service may be replaced now: it says so,
// it is not running, or the deadline has passed (D-255: never give up the
// switch; a stopped Run is picked up again by the new version). A service that
// lost the drain (it restarted) is asked again, never taken for ready.
func (d *Deployer) drainReady(ctx context.Context, job *drainJob) bool {
	s := job.s
	var st DrainState
	err := lifecycleDo(ctx, s, http.MethodGet, "/drain", nil, &st)
	switch {
	case err != nil && !d.up(s):
		return true
	case err == nil && st.Draining && st.Ready:
		return true
	case err == nil && !st.Draining:
		_ = d.sendDrain(ctx, s)
	}
	if !d.Clock.Now().Before(job.deadline) {
		d.notify("服务 %s 排空超过 %s 仍有任务未结束，强制切换到新版本；被中断的任务由新版本接手", s.Name, DrainMax)
		return true
	}
	why := "等服务排空"
	if len(st.WaitingOn) > 0 {
		why += "：" + strings.Join(st.WaitingOn, "、")
	}
	d.showWait(s, why, job.manual)
	return false
}

// resume tells s to start working normally again. It runs after every deploy
// that drained s, also when keeper was cancelled, so its context is detached.
func (d *Deployer) resume(ctx context.Context, s *services.Service) {
	if s.Lifecycle == "" {
		return
	}
	ctx, cancel := clock.WithTimeout(context.WithoutCancel(ctx), d.Clock, 15*time.Second)
	defer cancel()
	if err := lifecycleDo(ctx, s, http.MethodPost, "/resume", nil, nil); err != nil && d.up(s) {
		d.notify("服务 %s 没能恢复正常工作（%v）；排空最迟 %s 后由服务自己撤销", s.Name, err, DrainMax+drainSlack)
	}
}

// ResumeAll resumes every service that has a lifecycle; the keeper does it at
// start, because the keeper before it may have died while draining one.
func (d *Deployer) ResumeAll(ctx context.Context, all []*services.Service) {
	for _, s := range all {
		if s.Lifecycle != "" && d.up(s) {
			d.resume(ctx, s)
		}
	}
}
