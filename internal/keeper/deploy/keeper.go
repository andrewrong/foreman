package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// Request is one deploy trigger, a file in <home>/keeper/inbox. foremand
// writes one after a merge (Files = what the merge changed); `foreman deploy`
// writes one with Manual set.
type Request struct {
	ID      string   `json:"id"`
	Repo    string   `json:"repo,omitempty"`
	Files   []string `json:"files,omitempty"`
	Service string   `json:"service,omitempty"`
	SHA     string   `json:"sha,omitempty"`
	Manual  bool     `json:"manual,omitempty"`
}

func inbox(home string) string { return filepath.Join(home, "keeper", "inbox") }

// Enqueue writes r into the inbox atomically; the keeper picks it up on its
// next poll. A zero ID is filled in.
func Enqueue(home string, r Request) error {
	dir := inbox(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".req-*")
	if err != nil {
		return err
	}
	if r.ID == "" {
		r.ID = strings.TrimPrefix(filepath.Base(f.Name()), ".req-")
	}
	raw, _ := json.Marshal(r)
	_, werr := f.Write(raw)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(f.Name())
		return werr
	}
	return os.Rename(f.Name(), filepath.Join(dir, r.ID+".json"))
}

// Keeper is the loop: it drains the inbox, deploys, keeps services running
// and re-executes itself when its binary was replaced.
type Keeper struct {
	Home     string
	Clock    clock.Clock
	Dep      *Deployer
	Sup      *supervise.Supervisor
	Services func() (map[string]*services.Service, error)
	// Ask delivers the owner's question when a merge touches a hold path.
	Ask    func(ctx context.Context, a ask.Ask) error
	Notify func(string)
	// SelfBin is the binary the keeper runs from after an update; when its
	// file changes the keeper executes it again (nothing deploying).
	SelfBin string
	Reexec  func(path string) error
	Tick    time.Duration

	selfID string
}

func fileID(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d/%d", fi.ModTime().UnixNano(), fi.Size())
}

func (k *Keeper) notify(format string, a ...any) {
	if k.Notify != nil {
		k.Notify(fmt.Sprintf(format, a...))
	}
}

func sorted(m map[string]*services.Service) []*services.Service {
	out := make([]*services.Service, 0, len(m))
	for _, s := range m {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Run adopts what still runs, then polls until ctx ends.
func (k *Keeper) Run(ctx context.Context) error {
	k.selfID = fileID(k.SelfBin)
	if m, err := k.Services(); err == nil {
		for _, s := range sorted(m) {
			k.Sup.Adopt(Spec(s))
		}
	}
	tick := k.Tick
	if tick <= 0 {
		tick = 5 * time.Second
	}
	for {
		if err := k.Poll(ctx); err != nil {
			k.notify("keeper：%v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-k.Clock.After(tick):
		}
	}
}

// Poll is one round: inbox, supervision, self re-execution.
func (k *Keeper) Poll(ctx context.Context) error {
	m, err := k.Services()
	if err != nil {
		return fmt.Errorf("services.toml: %w", err)
	}
	all := sorted(m)
	if err := k.drain(ctx, m, all); err != nil {
		return err
	}
	var specs []supervise.Spec
	for _, s := range all {
		if s.Boot {
			specs = append(specs, Spec(s))
		}
	}
	k.Sup.Reconcile(ctx, specs)
	if k.SelfBin != "" && fileID(k.SelfBin) != k.selfID {
		re := k.Reexec
		if re == nil {
			re = func(p string) error { return syscall.Exec(p, os.Args, os.Environ()) }
		}
		return re(k.SelfBin)
	}
	return nil
}

func (k *Keeper) drain(ctx context.Context, m map[string]*services.Service, all []*services.Service) error {
	ents, _ := os.ReadDir(inbox(k.Home))
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(inbox(k.Home), e.Name())
		raw, err := os.ReadFile(p)
		var r Request
		if err == nil {
			err = json.Unmarshal(raw, &r)
		}
		if err != nil {
			_ = os.Rename(p, p+".bad")
			k.notify("keeper：请求 %s 无法读取：%v", e.Name(), err)
			continue
		}
		_ = os.Remove(p)
		k.handle(ctx, r, m, all)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func (k *Keeper) handle(ctx context.Context, r Request, m map[string]*services.Service, all []*services.Service) {
	if r.Service != "" {
		s := m[r.Service]
		if s == nil {
			k.notify("foreman deploy：没有声明的服务 %s", r.Service)
			return
		}
		k.Dep.Deploy(ctx, []*services.Service{s}, r.SHA, true)
		return
	}
	var auto []*services.Service
	for _, s := range all {
		if s.Repo != r.Repo {
			continue
		}
		dec, hits := s.Decide(r.Files)
		if len(r.Files) == 0 && s.Deploy == "auto" && len(s.DeployHoldPaths) > 0 {
			dec, hits = services.Hold, []string{"（改动的文件未知）"} // cannot rule the hold paths out
		}
		switch dec {
		case services.Auto:
			auto = append(auto, s)
		case services.Hold:
			a := HoldAsk(s, r.ID, hits)
			if err := a.Validate(); err != nil {
				k.notify("keeper：部署询问无效：%v", err)
			} else if k.Ask != nil {
				if err := k.Ask(ctx, a); err != nil {
					k.notify("keeper：部署询问发送失败：%v", err)
				}
			}
		}
	}
	if len(auto) > 0 {
		k.Dep.Deploy(ctx, auto, r.SHA, false)
	}
}

// HoldAsk is the structured question (D-134, category B: data) for a merge
// that touches deploy_hold_paths. The service is not deployed until the owner
// runs `foreman deploy <service>`.
func HoldAsk(s *services.Service, reqID string, hits []string) ask.Ask {
	shown := hits
	if len(shown) > 3 {
		shown = append(append([]string{}, hits[:3]...), fmt.Sprintf("等 %d 个文件", len(hits)))
	}
	return ask.Ask{
		ID: "deploy-" + s.Name + "-" + reqID, HItem: "keeper", Subject: s.Name, Category: "B",
		Title:     fmt.Sprintf("要部署 %s 吗？合并改动了数据库迁移", s.Name),
		Situation: fmt.Sprintf("已合并的改动命中 %s 的 deploy_hold_paths：%s。迁移不由 keeper 执行，部署前需要你确认数据已就绪。", s.Name, strings.Join(shown, "、")),
		What:      "合并改动命中 deploy_hold_paths，keeper 没有自动部署 " + s.Name,
		Changes:   "选部署：你运行 foreman deploy " + s.Name + " 后 keeper 构建并切换；选等一等：服务保持当前版本",
		Checked:   "只比对了合并改动的文件路径",
		Options: []ask.Option{
			{ID: "deploy", Label: "部署", Effect: "你运行 foreman deploy " + s.Name + " 后构建并切换，失败自动回滚"},
			{ID: "wait", Label: "等一等", Effect: "保持当前版本，不部署；之后可随时手动部署"},
		},
		Recommended: "wait",
	}
}
