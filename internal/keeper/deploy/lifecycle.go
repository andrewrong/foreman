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

// finalWait waits right before the switch. A service with a lifecycle is
// drained and keeper polls it until it reports ready (drained is set once
// drain was sent, so the caller resumes); others are asked by busy_check.
func (d *Deployer) finalWait(ctx context.Context, s *services.Service, drained *bool, manual bool) error {
	if s.Lifecycle == "" {
		if !manual {
			return nil // busyDefer just asked; an automatic deploy never blocks the keeper loop
		}
		return d.waitIdle(ctx, s)
	}
	dl := d.Clock.Now().Add(DrainMax)
	ttl := int((DrainMax + drainSlack) / time.Second)
	drain := func() error {
		*drained = true
		return lifecycleDo(ctx, s, http.MethodPost, "/drain", map[string]int{"ttl_seconds": ttl}, nil)
	}
	if err := drain(); err != nil && !d.up(s) {
		return nil // nothing runs, nothing to drain
	}
	for {
		var st DrainState
		err := lifecycleDo(ctx, s, http.MethodGet, "/drain", nil, &st)
		switch {
		case err != nil && !d.up(s):
			return nil
		case err == nil && st.Draining && st.Ready:
			return nil
		case err == nil && !st.Draining:
			_ = drain() // the service lost the drain (it restarted): ask again, never take it for ready
		}
		if !d.Clock.Now().Before(dl) { // D-255: never give up the switch; a stopped Run is picked up again by the new version
			d.notify("服务 %s 排空超过 %s 仍有任务未结束，强制切换到新版本；被中断的任务由新版本接手", s.Name, DrainMax)
			return nil
		}
		why := "等服务排空"
		if len(st.WaitingOn) > 0 {
			why += "：" + strings.Join(st.WaitingOn, "、")
		}
		d.showWait(s, why, manual)
		if err := d.wait(ctx, BusyEvery); err != nil {
			return err
		}
	}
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
