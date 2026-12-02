package deploy

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

const (
	// ciAncestorCap is how many commits below the target the gate looks at for
	// a workflow the target did not trigger; a longer range stays "none".
	ciAncestorCap = 30
	// ciSettle is how old a commit must be before "no run" can mean "not
	// triggered": younger, the forge may just not have created the run yet.
	ciSettle = 5 * time.Minute
)

// OwnerGate is the Deployer Gate that requires CI green on the commit for
// services that deploy from a named branch (foreman itself, from dev/v1) or
// name the workflows that must pass (ci_workflows, D-171). A workflow the
// commit did not trigger (a paths filter skipped it) is judged by the newest
// commit between the live version and this one that did run it (D-214).
func (d *Deployer) OwnerGate(o Owner) func(context.Context, *services.Service, string) (bool, string) {
	return func(ctx context.Context, s *services.Service, sha string) (bool, string) {
		if s.Ref == "" && len(s.CIWorkflows) == 0 {
			return true, ""
		}
		state, err := o.CI(ctx, s.Repo, sha, s.CIWorkflows)
		switch {
		case err != nil:
			return false, "无法确认 CI 状态：" + err.Error()
		case state == "green":
			return true, ""
		case state == "none" && len(s.CIWorkflows) > 0:
			return d.gateByAncestors(ctx, o, s, sha)
		}
		return false, fmt.Sprintf("提交 %s 的 CI 未通过或未完成（%s）", short(sha), state)
	}
}

// gateByAncestors judges each named workflow on its own: the commit's own run
// when it has one, else the newest older commit since the live version that
// has one. No such commit at all, over a fully walked range, means the
// workflow's paths did not change since the live version: nothing to wait for.
func (d *Deployer) gateByAncestors(ctx context.Context, o Owner, s *services.Service, sha string) (bool, string) {
	older, complete := d.ancestors(ctx, s, sha)
	for _, w := range s.CIWorkflows {
		state, err := o.CI(ctx, s.Repo, sha, []string{w})
		if err != nil {
			return false, "无法确认 CI 状态：" + err.Error()
		}
		at := sha
		for i := 0; state == "none" && i < len(older); i++ {
			at = older[i]
			if state, err = o.CI(ctx, s.Repo, at, []string{w}); err != nil {
				return false, "无法确认 CI 状态：" + err.Error()
			}
		}
		switch {
		case state == "green":
		case state == "none" && complete:
		case state == "none":
			return false, fmt.Sprintf("提交 %s 的 CI 未通过或未完成（%s：none）", short(sha), w)
		case at != sha:
			return false, fmt.Sprintf("提交 %s 没有触发 %s，按此前最近运行它的提交 %s 判定：未通过或未完成（%s）", short(sha), w, short(at), state)
		default:
			return false, fmt.Sprintf("提交 %s 的 CI 未通过或未完成（%s：%s）", short(sha), w, state)
		}
	}
	return true, ""
}

// ancestors lists the commits after the live version up to, not including,
// sha, newest first. complete says the list reaches the live version, so that
// "none on all of them" is an answer; it is false when the target is too young
// to tell "not triggered" from "not created yet", there is no live version, or
// the range is longer than ciAncestorCap.
func (d *Deployer) ancestors(ctx context.Context, s *services.Service, sha string) (older []string, complete bool) {
	dir, from := d.workspaceDir(s.Repo), CurrentSHA(s)
	ts, err := git(ctx, dir, "show", "-s", "--format=%ct", sha)
	secs, perr := strconv.ParseInt(ts, 10, 64)
	if err != nil || perr != nil {
		return nil, false
	}
	young := d.Clock.Now().Sub(time.Unix(secs, 0)) < ciSettle
	rng := sha
	if from != "" {
		rng = from + ".." + sha
	}
	out, err := git(ctx, dir, "rev-list", "--max-count="+strconv.Itoa(ciAncestorCap+2), rng)
	if err != nil {
		return nil, false
	}
	list := strings.Fields(out)
	if len(list) > 0 {
		list = list[1:] // sha itself
	}
	if len(list) > ciAncestorCap {
		return list[:ciAncestorCap], false
	}
	return list, from != "" && !young
}
