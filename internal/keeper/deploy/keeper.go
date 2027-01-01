package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy/retry"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// Request is one deploy trigger, a file in <home>/keeper/inbox. foremand
// writes one after a merge (Files = what the merge changed); `foreman deploy`
// writes one with Manual set.
type Request struct {
	ID       string   `json:"id"`
	Repo     string   `json:"repo,omitempty"`
	Files    []string `json:"files,omitempty"`
	Service  string   `json:"service,omitempty"`
	Services []string `json:"services,omitempty"` // one batch of several services (D-498)
	SHA      string   `json:"sha,omitempty"`
	Manual   bool     `json:"manual,omitempty"`
	// Restart asks for a restart of Service on its current version
	// (`foreman restart`, D-161): same drain, health check and resume as a
	// deploy, no build.
	Restart bool `json:"restart,omitempty"`
	// Stop and Start are `foreman stop|start <service>` (D-208): the owner's
	// stop marker plus the process group, and its removal.
	Stop  bool `json:"stop,omitempty"`
	Start bool `json:"start,omitempty"`
	// Takeover lets a manual deploy of a docker service replace containers of
	// its compose project that another deployment created (D-345).
	Takeover bool `json:"takeover,omitempty"`
	// Edit is an AI-proposed change of one non-secret key of services.toml
	// (D-377): validated, put to the owner, applied only on their tap.
	Edit *services.Edit `json:"edit,omitempty"`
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
	// DeployFailed tells the owner windows that a service stays behind its
	// merged target (D-415); nil: the keeper's own notice is all there is. A
	// non-nil error is retried at the next poll.
	DeployFailed func(context.Context, DeployFailure) error
	// Owner takes questions and notices to the owner (nil: log only); Out is
	// the notice outbox the Notify func of the other parts writes to.
	Owner  Owner
	Out    *ownerask.Outbox
	Notify func(string)
	// Log takes a line for notices.log that must not reach the owner (D-625);
	// nil: Notify is not used for it, the line is dropped.
	Log func(string)
	// SelfBin is the binary the keeper runs from after an update; when its
	// file changes the keeper executes it again (nothing deploying).
	SelfBin string
	Reexec  func(path string) error
	// ConfigCheck says whether the binary at path accepts the live config; a
	// binary that does not is never executed (D-307). Nil: no check.
	ConfigCheck func(ctx context.Context, bin string) error
	// CheckServices judges a candidate services.toml the way `foreman config
	// check` does, before a proposal is put to the owner (D-377). Nil: only the
	// services parser judges it.
	CheckServices func(ctx context.Context, candidate []byte) error
	// DockerWatch observes docker containers every poll, rate-limiting itself (D-472); nil: off.
	DockerWatch func(ctx context.Context, all []*services.Service)
	Tick        time.Duration

	selfID     string
	refusedID  string // binary and reason of the refusal the owner was last told
	refusedWhy string
	pollErr    string              // text of the poll error the owner was last told, "" after a good poll
	pend       map[string]*pending // deploys the Gate said not yet to
	gateLogged map[string]string   // service -> "sha|gate" of the last refusal written to Log (D-625)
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
	return slices.SortedFunc(maps.Values(m), func(a, b *services.Service) int { return strings.Compare(a.Name, b.Name) })
}

// Run adopts what still runs, then polls until ctx ends.
func (k *Keeper) Run(ctx context.Context) error {
	k.selfID = fileID(k.SelfBin)
	supervise.RoundStarting(k.Home, k.Clock.Now()) // before resuming: the due on file is the last keeper's (D-728)
	if m, err := k.Services(); err == nil {
		all := sorted(m)
		for _, s := range all {
			k.Sup.Adopt(Spec(s))
		}
		// One keeper per home (keeper.lock): a service still draining now was
		// drained by a keeper that died.
		k.Dep.ResumeAll(ctx, all)
		k.loadPending(all)
	}
	tick := k.Tick
	if tick <= 0 {
		tick = 5 * time.Second
	}
	for {
		if err := k.Poll(ctx); err == nil {
			k.pollErr = ""
		} else if err.Error() != k.pollErr { // the same error every tick is one notice (D-348)
			k.pollErr = err.Error()
			k.notify("keeper：%v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-k.Clock.After(tick):
		}
	}
}

// DeployFailure is what the owner windows are told about a service that stays
// behind its merged target (D-415).
type DeployFailure = retry.Report

// retries is the retry schedule of failed deploys, over the services m.
func (k *Keeper) retries(m map[string]*services.Service) *retry.Tracker {
	return &retry.Tracker{Clock: k.Clock, Notify: k.notify, Tell: k.DeployFailed,
		Redeploy: func(ctx context.Context, s *services.Service) {
			k.after(ctx, k.Dep.Deploy(ctx, []*services.Service{s}, "", false), m)
		}}
}

// Poll is one round: inbox, supervision, self re-execution.
func (k *Keeper) Poll(ctx context.Context) error {
	m, err := k.Services()
	if err != nil {
		return fmt.Errorf("services.toml: %w", err)
	}
	all := sorted(m)
	if k.Out != nil {
		k.Out.Flush(ctx)
	}
	adv := k.Dep.Advance(ctx) // switches that waited for a drain (D-292)
	k.after(ctx, adv, m)
	if err := k.drain(ctx, m, all); err != nil {
		return err
	}
	k.processHolds(ctx, m)
	if k.processEdits(ctx, adv) { // services.toml was rewritten: supervise what it says now
		if m, err = k.Services(); err != nil {
			return fmt.Errorf("services.toml: %w", err)
		}
		all = sorted(m)
	}
	k.retryPending(ctx, m)
	k.retries(m).Poll(ctx, m)
	var specs []supervise.Spec
	for _, s := range all {
		// boot services start with the keeper; the others only come back after a crash (D-479)
		if s.Boot || (s.Way != "docker" && !s.IsInstall() && Spec(s).Ran()) {
			specs = append(specs, Spec(s))
		}
	}
	k.Sup.Reconcile(ctx, specs)
	if k.DockerWatch != nil {
		k.DockerWatch(ctx, all)
	}
	supervise.RoundDone(k.Home, k.Clock.Now())                                  // `foreman status` reads it (D-628)
	if k.SelfBin != "" && fileID(k.SelfBin) != k.selfID && !k.Dep.Switching() { // not while a switch waits for its drain (D-574)
		if k.ConfigCheck != nil {
			if err := k.ConfigCheck(ctx, k.SelfBin); errors.Is(err, ErrConfigUnverifiable) {
				k.notify("keeper：新版本的 keeper 无法验证是否接受现行配置，照常切换：%v", err)
			} else if err != nil {
				// Executing a release that rejects the live config would end the
				// keeper, and nothing would restart it (D-307): stay on this one.
				if id := fileID(k.SelfBin); k.refusedID != id || k.refusedWhy != err.Error() {
					k.refusedID, k.refusedWhy = id, err.Error()
					k.notify("keeper：拒绝切换到新版本的 keeper（它不接受现行配置），继续运行当前版本：%v", err)
				}
				return nil
			}
		}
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
	if r.Edit != nil {
		k.editor().Open(ctx, r.ID, *r.Edit, m)
		return
	}
	var batch []*services.Service // one batch shares its builds (D-498)
	for _, n := range append(r.Services, r.Service) {
		if n == "" {
			continue
		}
		if m[n] == nil {
			k.notify("foreman deploy：没有声明的服务 %s", n)
			return // nothing is deployed from a request naming an unknown service
		}
		batch = append(batch, m[n])
	}
	if len(batch) > 0 {
		switch s := batch[0]; {
		case r.Stop:
			k.Dep.StopService(ctx, s)
		case r.Start:
			k.Dep.StartService(ctx, s)
		case r.Restart:
			k.Dep.Restart(ctx, s) // leaves a deploy that waits for CI alone
		default:
			k.after(ctx, k.Dep.deploy(ctx, batch, r.SHA, true, r.Takeover), m)
		}
		return
	}
	var auto []*services.Service
	k.Dep.Refresh(ctx, r.Repo)
	for _, s := range all {
		if s.External() || s.Repo != r.Repo {
			continue
		}
		dec, hits := s.Decide(r.Files)
		if dec == services.Skip && s.Deploy == "auto" && len(s.DeployPaths) > 0 {
			// The merge itself touched nothing that deploys the service, but the head may
			// carry an earlier merge that was waiting or failed: the diff since the live
			// version decides (Deployer.notAffected), not this request's files.
			dec = services.Auto
		}
		if len(r.Files) == 0 && s.Deploy == "auto" && len(s.DeployHoldPaths) > 0 {
			dec, hits = services.Hold, []string{"（改动的文件未知）"} // cannot rule the hold paths out
		}
		switch dec {
		case services.Auto:
			auto = append(auto, s)
		case services.Hold:
			k.openHold(s, r.ID, "已合并的改动命中 deploy_hold_paths："+strings.Join(hits, "、"))
		}
	}
	if len(auto) > 0 {
		k.after(ctx, k.Dep.Deploy(ctx, auto, r.SHA, false), m)
	}
}
