package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// Owner is how the keeper reaches the owner: through foremand, which sends the
// messages and keeps the answers (the Unix-socket API, wired by the cli).
type Owner interface {
	// Notice sends plain text through foremand's normal notify path.
	Notice(ctx context.Context, text string) error
	// Ask opens a structured ask (D-134); asking twice with one ID is fine.
	Ask(ctx context.Context, a ask.Ask) error
	// Answer is the chosen option id of the ask, "" while it is open.
	Answer(ctx context.Context, id string) (string, error)
	// CI is ops.CIWorkflowsState of the commit over the named workflows (none:
	// "test"): green, pending, failed or none.
	CI(ctx context.Context, repo, sha string, workflows []string) (string, error)
}

// Outbox records every notice in notices.log and the output, and delivers it
// through the Owner. A notice the Owner cannot take (foremand down) waits in
// keeper/outbox and is retried by Flush, oldest first.
type Outbox struct {
	Home  string
	Out   io.Writer
	Clock clock.Clock
	Owner Owner // nil: log only
}

func (o *Outbox) dir() string { return filepath.Join(o.Home, "keeper", "outbox") }

// Send logs msg and tries to deliver it now.
func (o *Outbox) Send(msg string) {
	line := o.Clock.Now().Format("2006-01-02 15:04:05 ") + msg + "\n"
	if o.Out != nil {
		_, _ = io.WriteString(o.Out, line)
	}
	_ = os.MkdirAll(filepath.Join(o.Home, "keeper"), 0o700)
	if f, err := os.OpenFile(filepath.Join(o.Home, "keeper", "notices.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		_, _ = f.WriteString(line)
		f.Close()
	}
	if o.Owner == nil {
		return
	}
	ctx, cancel := clock.WithTimeout(context.Background(), o.Clock, 10*time.Second)
	defer cancel()
	if o.Owner.Notice(ctx, msg) == nil {
		return
	}
	if err := os.MkdirAll(o.dir(), 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(o.dir(), fmt.Sprintf("%020d.txt", o.Clock.Now().UnixNano())), []byte(msg), 0o600)
	}
}

// Flush retries the waiting notices; it stops at the first failure.
func (o *Outbox) Flush(ctx context.Context) {
	if o.Owner == nil {
		return
	}
	ents, _ := os.ReadDir(o.dir())
	for _, e := range ents {
		p := filepath.Join(o.dir(), e.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if o.Owner.Notice(ctx, string(raw)) != nil {
			return
		}
		_ = os.Remove(p)
	}
}

// hold is a deploy waiting for the owner's answer.
type hold struct {
	Ask     ask.Ask `json:"ask"`
	Service string  `json:"service"`
	Sent    bool    `json:"sent"`
}

func (k *Keeper) holdsDir() string { return filepath.Join(k.Home, "keeper", "holds") }

func (k *Keeper) saveHold(h hold) {
	_ = os.MkdirAll(k.holdsDir(), 0o700)
	raw, _ := json.Marshal(h)
	_ = os.WriteFile(filepath.Join(k.holdsDir(), h.Ask.ID+".json"), raw, 0o600)
}

// openHold records the owner question of a deploy that must not go out by
// itself; processHolds delivers it and reads the answer back.
func (k *Keeper) openHold(s *services.Service, reqID, why string) {
	a := HoldAsk(s, reqID, why)
	if err := a.Validate(); err != nil {
		k.notify("keeper：部署询问无效：%v", err)
		return
	}
	k.saveHold(hold{Ask: a, Service: s.Name})
}

// processHolds sends unsent questions and acts on answers: "deploy" and
// "recheck" run the owner's deploy (which runs migrate and migrate_check first,
// D-227; a failure holds it again), anything else leaves the service as it is. Without an Owner
// the question is only announced; `foreman deploy <service>` then decides.
func (k *Keeper) processHolds(ctx context.Context, m map[string]*services.Service) {
	ents, _ := os.ReadDir(k.holdsDir())
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	for _, e := range ents {
		p := filepath.Join(k.holdsDir(), e.Name())
		var h hold
		if raw, err := os.ReadFile(p); err != nil || json.Unmarshal(raw, &h) != nil {
			continue
		}
		if k.Owner == nil {
			k.notify("%s", h.Ask.Text())
			_ = os.Remove(p)
			continue
		}
		if !h.Sent {
			if err := k.Owner.Ask(ctx, h.Ask); err != nil {
				continue // foremand down: try again next poll
			}
			h.Sent = true
			k.saveHold(h)
		}
		ans, err := k.Owner.Answer(ctx, h.Ask.ID)
		if err != nil || ans == "" {
			continue
		}
		_ = os.Remove(p)
		if s := m[h.Service]; (ans == "deploy" || ans == "recheck") && s != nil {
			k.after(ctx, k.Dep.Deploy(ctx, []*services.Service{s}, "", true), m)
		} else {
			k.notify("服务 %s 保持当前版本（owner 选择等一等）", h.Service)
		}
	}
}

// RetryEvery is how often a deploy the gate said "not yet" to is tried again;
// RetryFor is how long the keeper keeps trying.
const (
	RetryEvery = time.Minute
	RetryFor   = 6 * time.Hour
)

// after handles what a Deploy call reports: waits (CI, busy service, deploy
// window) are retried later and kept on disk, migrate_check holds become owner
// questions.
func (k *Keeper) after(ctx context.Context, rs []Result, m map[string]*services.Service) {
	now := k.Clock.Now()
	for _, r := range rs {
		s := m[r.Service]
		switch {
		case r.Result == ResultDraining:
			// the switch waits for the drain in Dep.parked; its status line stays until it is done (D-292)
		case r.Retry:
			if k.pend == nil {
				k.pend = map[string]*pending{}
			}
			if k.pend[r.Service] == nil {
				k.pend[r.Service] = &pending{since: now, limit: RetryFor}
			}
			p := k.pend[r.Service]
			p.next, p.why = now.Add(RetryEvery), r.Detail
			p.busySince = k.Dep.busySince(r.Service)
			p.waitFor(r.Wait, r.RetryFor, now)
			if s != nil {
				savePending(s, p)
			}
		case r.Hold:
			k.dropPending(r.Service, s)
			if s != nil {
				k.openHold(s, fmt.Sprintf("%s-%d", short(r.To), now.Unix()), r.Detail)
			}
		default:
			k.dropPending(r.Service, s)
		}
	}
}

func (k *Keeper) dropPending(name string, s *services.Service) {
	delete(k.pend, name)
	k.Dep.forgetBusy(name)
	if s != nil {
		clearPending(s)
	}
}

// retryPending tries the waiting deploys again once their time has come.
func (k *Keeper) retryPending(ctx context.Context, m map[string]*services.Service) {
	now := k.Clock.Now()
	names := make([]string, 0, len(k.pend))
	for n := range k.pend {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p, s := k.pend[n], m[n]
		switch {
		case s == nil:
			delete(k.pend, n)
		case p.expired(now):
			k.dropPending(n, s)
			k.notify("服务 %s 的新版本等了 %s 仍没能部署（%s），不再自动重试；有新的合并或 foreman deploy %s 会再试", n, humanDur(now.Sub(p.since).Truncate(time.Minute)), p.why, n)
		case !now.Before(p.next):
			k.after(ctx, k.Dep.Deploy(ctx, []*services.Service{s}, "", false), m)
		}
	}
}

// HoldAsk is the structured question (D-134, category B: data) for a deploy
// that may need a database migration: a merge that touched deploy_hold_paths,
// or a migrate_check that found one pending. why says which. What a tap on
// the first option does depends on the service (D-227): with migrate the
// keeper runs the migration and then the check; with only migrate_check the
// owner runs the migration and the keeper re-checks; with neither the keeper
// has nothing to verify and the owner's word is all there is.
func HoldAsk(s *services.Service, reqID, why string) ask.Ask {
	if len([]rune(why)) > 160 {
		why = string([]rune(why)[:160]) + "…"
	}
	why = strings.TrimSpace(why)
	wait := ask.Option{ID: "wait", Label: "等一等", Effect: "保持当前版本，不部署；之后可用 foreman deploy " + s.Name + " 手动部署"}
	a := ask.Ask{
		ID: "keeper-deploy-" + s.Name + "-" + reqID, HItem: "keeper", Subject: s.Name, Category: "B",
		Title:       fmt.Sprintf("要部署 %s 吗？可能涉及数据库迁移", s.Name),
		What:        "keeper 没有自动部署 " + s.Name + "：" + why,
		Recommended: "wait",
	}
	switch {
	case len(s.Migrate) > 0:
		a.Situation = why + "。选部署：keeper 会先替你执行数据库迁移。"
		a.Changes = "选部署：keeper 先执行数据库迁移，再运行迁移检查，都通过才切换服务；任何一步失败都不切换，服务保持当前版本并再问你一次；选等一等：服务保持当前版本"
		a.Checked = "迁移命令与 migrate_check 的退出码"
		a.Options = []ask.Option{{ID: "deploy", Label: "部署（先执行迁移）", Effect: "keeper 先执行数据库迁移再核对，通过后才构建切换；失败则不切换"}, wait}
	case len(s.MigrateCheck) > 0:
		a.Situation = why + "。keeper 不会执行迁移，需要你先自己执行；选重新检查时 keeper 会再运行 migrate_check，通过才部署。"
		a.Changes = "选重新检查：keeper 运行 migrate_check，通过才切换服务，未通过则不切换并再问你一次；选等一等：服务保持当前版本"
		a.Checked = "migrate_check 的退出码"
		a.Options = []ask.Option{{ID: "recheck", Label: "我已执行迁移，重新检查", Effect: "keeper 不执行迁移，只运行 migrate_check；通过才部署，未通过不部署"}, wait}
	default:
		a.Situation = why + "。keeper 不会执行迁移，也没有可核对的检查，无法确认迁移是否已执行；只有你已经自己执行过迁移才选部署。"
		a.Changes = "选部署：keeper 立即构建并切换，失败自动回滚；迁移不由 keeper 执行，也不会被核对；选等一等：服务保持当前版本"
		a.Checked = "只比对了合并改动的文件路径"
		a.Options = []ask.Option{{ID: "deploy", Label: "我已执行迁移，部署", Effect: "不执行也不核对迁移，直接构建切换；没执行过迁移请选等一等"}, wait}
	}
	return a
}
