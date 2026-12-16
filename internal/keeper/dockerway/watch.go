package dockerway

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// DefaultWatchEvery is how often the watch inspects the docker services: a
// minute of the keeper's clock, so the poll tick (5s) does not hit docker.
const DefaultWatchEvery = time.Minute

// badChecks is how many consecutive stopped or unhealthy checks make a
// problem worth an owner notice.
const badChecks = 2

// Watcher observes the containers of every deployed way = "docker" service
// after the deploy has settled (D-472). It never restarts anything: docker's
// restart policy stays the recovery. The verdict goes to run/docker-watch.json
// for `foreman status`; a problem that lasts badChecks checks, and its end,
// is one owner notice each.
type Watcher struct {
	Way    *Way
	Clock  clock.Clock
	Notify func(string)

	last time.Time
}

// Poll checks every deployed docker service of all, at most once per
// DefaultWatchEvery; one the owner stopped is skipped.
func (w *Watcher) Poll(ctx context.Context, all []*services.Service) {
	now := w.Clock.Now()
	if !w.last.IsZero() && now.Sub(w.last) < DefaultWatchEvery {
		return
	}
	w.last = now
	for _, s := range all {
		if s.Way != "docker" {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.Dir, "current")); err != nil {
			continue // never deployed: no containers are expected
		}
		if (supervise.Spec{Name: s.Name, Dir: s.Dir}).OwnerStopped() {
			supervise.WriteDocker(s.Dir, supervise.DockerState{}) // D-478: the owner's stop is no problem, and starts the count over
			continue
		}
		state, detail := w.Way.observe(ctx, s)
		w.record(s, state, detail, now)
	}
}

// observe reads the containers of s and its declared health URL. Stopped wins
// over unhealthy; a docker that does not answer is unknown, not a verdict.
func (w *Way) observe(ctx context.Context, s *services.Service) (state, detail string) {
	cs, err := w.containers(ctx, s)
	if err != nil {
		return supervise.DockerUnknown, err.Error()
	}
	if len(cs) == 0 {
		return supervise.DockerStopped, "compose 项目没有任何容器"
	}
	state = supervise.DockerRunning
	for _, c := range cs {
		switch {
		case c.State != "running" && c.State != "restarting":
			return supervise.DockerStopped, fmt.Sprintf("容器 %s 已停止（%s）", c.Name, c.State)
		case c.State == "restarting":
			state, detail = supervise.DockerUnhealthy, fmt.Sprintf("容器 %s 在反复重启", c.Name)
		case c.Health == "unhealthy" && state == supervise.DockerRunning:
			state, detail = supervise.DockerUnhealthy, fmt.Sprintf("容器 %s 健康检查失败（unhealthy）", c.Name)
		}
	}
	if state == supervise.DockerRunning && s.Health != "" && !w.healthy(ctx, s.Health) {
		return supervise.DockerUnhealthy, "健康检查地址 " + s.Health + " 没有通过"
	}
	return state, detail
}

// record publishes the verdict and sends the notices it calls for.
func (w *Watcher) record(s *services.Service, state, detail string, now time.Time) {
	prev, _ := supervise.ReadDocker(s.Dir)
	st := supervise.DockerState{State: state, Since: prev.Since, Detail: detail, Bad: prev.Bad, Notified: prev.Notified}
	if state != prev.State {
		st.Since = now
	}
	switch state {
	case supervise.DockerRunning:
		if prev.Notified {
			w.Notify(fmt.Sprintf("服务 %s 已恢复运行（docker 容器与健康检查正常）", s.Name))
		}
		st.Bad, st.Notified = 0, false
	case supervise.DockerStopped, supervise.DockerUnhealthy:
		st.Bad++
		if st.Bad >= badChecks && !st.Notified {
			st.Notified = true
			what := "不健康"
			if state == supervise.DockerStopped {
				what = "已停止"
			}
			w.Notify(fmt.Sprintf("服务 %s 的 docker 容器%s：%s。keeper 不会重启容器，由 docker 的重启策略恢复；仍不恢复请手动处理，或 foreman deploy %s 重新部署", s.Name, what, detail, s.Name))
		}
	}
	supervise.WriteDocker(s.Dir, st)
}
