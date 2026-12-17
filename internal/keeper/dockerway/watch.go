package dockerway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/healthlog"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// DefaultWatchEvery is how often the watch inspects the docker services: a
// minute of the keeper's clock, so the poll tick (5s) does not hit docker.
const DefaultWatchEvery = time.Minute

// badChecks is how many consecutive stopped or unhealthy checks make a
// problem worth an owner notice.
const badChecks = 2

// Owner is the owner's channel for the restart question (D-479).
type Owner interface {
	Ask(ctx context.Context, a ask.Ask) error
	Answer(ctx context.Context, id string) (string, error)
}

// Watcher observes the containers of every deployed way = "docker" service
// after the deploy has settled (D-472). It never restarts anything on its own:
// docker's restart policy stays the recovery, and a stop foreman did not do is
// a question to the owner whose "restart" is the only restart (D-479). The verdict goes to run/docker-watch.json
// for `foreman status`; a problem that lasts badChecks checks, and its end,
// is one owner notice each.
type Watcher struct {
	Way    *Way
	Clock  clock.Clock
	Owner  Owner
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
	var lost []string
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
		if w.record(ctx, s, state, detail, now) {
			lost = append(lost, s.Name)
		}
	}
	if len(lost) > 0 {
		w.Notify(fmt.Sprintf("docker 守护进程没有答复，无法确认服务 %s 的容器状态；状态显示为未知，恢复后会再检查", strings.Join(lost, "、")))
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

// record publishes the verdict and sends the notices and the question it calls
// for; it reports that docker's silence began (the owner is told once per
// outage by Poll, for all services at once).
func (w *Watcher) record(ctx context.Context, s *services.Service, state, detail string, now time.Time) (lost bool) {
	prev, _ := supervise.ReadDocker(s.Dir)
	st := prev
	st.State, st.Detail = state, detail
	if state != prev.State {
		st.Since = now
	}
	if state != supervise.DockerUnknown {
		st.Unreachable = false
	}
	switch state {
	case supervise.DockerUnknown:
		lost, st.Unreachable = !prev.Unreachable, true
	case supervise.DockerRunning:
		if prev.Notified {
			w.Notify(fmt.Sprintf("服务 %s 已恢复运行（docker 容器与健康检查正常）", s.Name))
		}
		st.Bad, st.Notified, st.AskID, st.AskDone = 0, false, "", false
	case supervise.DockerUnhealthy:
		st.Bad++
		if st.Bad >= badChecks && !st.Notified {
			st.Notified = true
			w.Notify(fmt.Sprintf("服务 %s 的 docker 容器不健康：%s。keeper 不会重启容器，由 docker 的重启策略恢复；仍不恢复请手动处理，或 foreman deploy %s 重新部署", s.Name, detail, s.Name))
		}
	case supervise.DockerStopped:
		st.Bad++
		switch {
		case st.AskID == "" && st.Bad >= badChecks:
			w.askRestart(ctx, s, &st)
		case st.AskID != "" && !st.AskDone:
			w.settle(ctx, s, &st)
		}
	}
	supervise.WriteDocker(s.Dir, st)
	switch state { // D-493: the health history keeps when the container went bad and came back
	case supervise.DockerRunning:
		healthlog.Record(s.Dir, "docker", healthlog.OK, "", now)
	case supervise.DockerStopped, supervise.DockerUnhealthy:
		healthlog.Record(s.Dir, "docker", healthlog.Bad, detail, now)
	}
	switch state { // D-501: and every poll is one check of the history bar; unknown is no verdict
	case supervise.DockerRunning:
		healthlog.RecordCheck(s.Dir, healthlog.Check{At: now, OK: true})
	case supervise.DockerStopped, supervise.DockerUnhealthy:
		healthlog.RecordCheck(s.Dir, healthlog.Check{At: now, Err: detail})
	}
	return lost
}

// askRestart asks the owner whether to bring a stopped service back. The id
// names the episode (its start), so a stop after the service ran again is a
// new question; a failed send is tried again at the next check.
func (w *Watcher) askRestart(ctx context.Context, s *services.Service, st *supervise.DockerState) {
	sum := sha256.Sum256([]byte(st.Since.Format(time.RFC3339Nano)))
	a := ask.Ask{ID: "keeper-dn-" + s.Name + "-" + hex.EncodeToString(sum[:4]), HItem: "keeper", Subject: s.Name, Category: "B", Recommended: "restart",
		Title:     fmt.Sprintf("服务 %s 的容器停了，要重启吗？", s.Name),
		Situation: fmt.Sprintf("服务 %s 的容器已连续两次检查都不在运行：%s。这不是 foreman stop 造成的", s.Name, st.Detail),
		What:      fmt.Sprintf("用当前版本重新创建并启动服务 %s 的容器（docker compose up）", s.Name),
		Changes:   "选重启：keeper 执行一次 compose up 并告诉你结果，失败不会自动重试。选忽略：什么都不做，这次停止不再问；它恢复运行后再停才会再问",
		Checked:   "docker 检查到容器不在运行，且没有 foreman stop 留下的停止标记（每分钟检查一次，连续两次）",
		Options: []ask.Option{
			{ID: "restart", Label: "重启", Effect: "compose up 重新创建并启动容器"},
			{ID: "ignore", Label: "忽略", Effect: "保持停止，这次停止不再询问"},
		}}
	if w.Owner.Ask(ctx, a) == nil {
		st.AskID, st.Notified = a.ID, true // Notified: its end is told as a recovery
	}
}

// settle carries out the owner's answer to the open question.
func (w *Watcher) settle(ctx context.Context, s *services.Service, st *supervise.DockerState) {
	answer, err := w.Owner.Answer(ctx, st.AskID)
	if err != nil || (answer != "restart" && answer != "ignore") {
		return
	}
	st.AskDone = true // before acting: a failed restart is told, never retried unasked
	if answer == "ignore" {
		return
	}
	if err := w.Way.Recreate(ctx, s); err != nil {
		w.Notify(fmt.Sprintf("服务 %s 按你的决定重启失败：%v；keeper 不会自动重试，处理后可用 foreman start %s", s.Name, err, s.Name))
		return
	}
	st.Notified = false // this notice is the whole story; no recovery notice after it
	w.Notify(fmt.Sprintf("服务 %s 已按你的决定重启（docker compose up），容器已运行", s.Name))
}
