package failure

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const maxStallWhat = 700

// scan lists the stalls of the work database and of the project checks.
func (s Stalls) scan(ctx context.Context, now time.Time) ([]Stall, error) {
	out, err := s.scanAsks(ctx)
	if err != nil {
		return nil, err
	}
	live, err := s.scanLive(ctx, now)
	if err != nil {
		return nil, err
	}
	return append(append(out, live...), s.scanChecks(ctx, now)...), nil
}

func parseTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}
	}
	return t
}

func clip(v string) string {
	r := []rune(strings.TrimSpace(v))
	if len(r) > maxStallWhat {
		return string(r[:maxStallWhat]) + "…"
	}
	return string(r)
}

// askActor picks who acts on an open ask by the hold it was raised for. A hand-off
// that foreman itself caused is the main window's; one from the project's own
// code is the project window's; cost, guardrail, access and turn limits are the
// owner's decisions (drop, spec trade-offs, pushing main).
func askActor(what, checked, state, fault string) Actor {
	switch {
	case fault != "" || strings.HasPrefix(what, "foreman 自身故障"):
		return ActorMain
	case state == "handed_off" || strings.HasPrefix(what, "需求已转人工接手"):
		return ActorProject
	}
	switch strings.TrimPrefix(checked, "蓝图状态机 hold_") {
	case "review":
		return ActorMain
	case "env":
		return ActorProject
	}
	return ActorOwner
}

func (s Stalls) scanAsks(ctx context.Context) (out []Stall, err error) {
	type row struct {
		id, req, what, checked, sent, state, from, fault, sig string
	}
	var rows []row
	err = s.Work.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT a.id, a.req_id, a.what, a.checked, a.sent_at,
			COALESCE(json_extract(r.bp, '$.state'), ''), COALESCE(json_extract(r.bp, '$.handoff_from'), ''),
			COALESCE(json_extract(r.bp, '$.fault'), ''), COALESCE(json_extract(r.bp, '$.signatures[#-1]'), '')
			FROM asks a JOIN requirements r ON r.id = a.req_id WHERE a.status = 'open' ORDER BY a.sent_at, a.id`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.id, &r.req, &r.what, &r.checked, &r.sent, &r.state, &r.from, &r.fault, &r.sig); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		actor := askActor(r.what, r.checked, r.state, r.fault)
		st := Stall{Category: "ask", Req: r.req, Project: model.ProjectOf(r.req), Since: parseTime(r.sent), Actor: actor,
			AskID: r.id, Signature: r.sig, CIFailure: r.state == "handed_off" && r.from == "ci_wait" && r.fault == ""}
		st.Key = fmt.Sprintf("ask/%s/%s", r.id, r.sig)
		st.Text = s.askText(ctx, st, r.what, actor)
		out = append(out, st)
	}
	return out, nil
}

func (s Stalls) askText(ctx context.Context, st Stall, what string, actor Actor) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "需求 %s 卡住，等人处理（询问 %s", st.Req, st.AskID)
	if st.Signature != "" {
		fmt.Fprintf(&sb, "，失败签名 %s", st.Signature)
	}
	sb.WriteString("）：\n" + clip(what))
	if deps := s.waiting(ctx, st.Req); len(deps) > 0 {
		fmt.Fprintf(&sb, "\n排在它后面等它的需求：%s", strings.Join(deps, "、"))
	}
	switch actor {
	case ActorMain:
		sb.WriteString("\n你要做的：这是 foreman 自己的缺陷或主窗口有权决定的事，请主窗口处理，修好后 foreman continue " + st.Req)
	default:
		sb.WriteString("\n你要做的：这是项目自己的代码或配置问题，请需求窗口处理（修好分支后 foreman continue " + st.Req + "）")
	}
	return sb.String()
}

// waiting lists the open requirements that wait behind req (their "after"
// names it); the stall of the root is told once with them, not once per waiter.
func (s Stalls) waiting(ctx context.Context, req string) []string {
	var ids []string
	_ = s.Work.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT r.id FROM requirements r WHERE EXISTS
			(SELECT 1 FROM json_each(r.after) j WHERE j.value = ?) ORDER BY r.id`, req)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id string
			if err := rs.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rs.Err()
	})
	return s.openOnly(ctx, ids)
}

func (s Stalls) openOnly(ctx context.Context, ids []string) []string {
	var open []string
	for _, id := range ids {
		if reqOpen(ctx, s.Work, s.logf, id) {
			open = append(open, id)
		}
	}
	return open
}

// scanLive lists merged requirements whose commit is not yet running: the
// deploy is foreman's to look at, or the owner's when every service it needs
// deploys by hand (D-433). One waiting for a deploy window is not late until
// the grace after the window opened has passed (D-438).
func (s Stalls) scanLive(ctx context.Context, now time.Time) (out []Stall, err error) {
	err = s.Work.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT req_id, project, merged_at, COALESCE(files, '[]') FROM req_live WHERE state = 'pending' ORDER BY merged_at`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var req, project, at, raw string
			if err := rs.Scan(&req, &project, &at, &raw); err != nil {
				return err
			}
			st := Stall{Key: "live/" + req + "/" + at, Category: "live", Req: req, Project: project, Since: parseTime(at), Actor: ActorMain,
				Text: fmt.Sprintf("需求 %s 已合并，但它的提交还没在服务里运行（合并于 %s）。\n你要做的：主窗口查看部署（foreman status、keeper 日志），部署没发生或失败就处理或重新触发。", req, at)}
			var files []string
			_ = json.Unmarshal([]byte(raw), &files)
			if s.DeployFrom != nil {
				// waiting for the deploy window is expected: the grace starts at its opening
				if from := s.DeployFrom(project, files, now); from.After(st.Since) {
					st.Since = from
				}
			}
			if s.ManualDeploy != nil {
				if names := s.ManualDeploy(project, files); len(names) > 0 {
					st.Actor = ActorDeployOwner
					st.Text = fmt.Sprintf("需求 %s 已合并（合并于 %s），正在等你手动部署：服务 %s 是手动部署（deploy 不是 auto），主窗口无权部署。\n你要做的：自己部署这个服务，部署后它的提交就会在服务里运行。", req, at, strings.Join(names, "、"))
				}
			}
			out = append(out, st)
		}
		return rs.Err()
	})
	return out, err
}

const seenPrefix = "stall_seen/check/"

// scanChecks lists the projects whose pre-work self-check fails or is still
// unchecked. The time a project was first seen so is kept in the global
// database; a project that passes again is forgotten. The text names the
// requirements of the project that wait behind the check.
func (s Stalls) scanChecks(ctx context.Context, now time.Time) []Stall {
	if s.Unchecked == nil {
		return nil
	}
	bad := s.Unchecked(ctx)
	names := make([]string, 0, len(bad))
	for p := range bad {
		names = append(names, p)
	}
	sort.Strings(names)
	var out []Stall
	for _, p := range names {
		seen := s.meta(ctx, seenPrefix+p)
		if seen == "" {
			seen = now.UTC().Format(time.RFC3339Nano)
			s.setMeta(ctx, seenPrefix+p, seen)
		}
		st := Stall{Key: "check/" + p + "/" + seen, Category: "check", Project: p, Since: parseTime(seen), Actor: ActorMain,
			Text: fmt.Sprintf("项目 %s 的开工前自检没有通过，它的需求都不会开工：%s\n你要做的：主窗口查看这项自检失败的原因；是 foreman 的缺陷就修，是项目配置问题就转给它的需求窗口。%s", p, clip(bad[p]), s.queued(ctx, p))}
		if s.Cause != nil {
			if c := s.Cause(p); c != "" {
				st.Key += "/" + c
			}
		}
		if ids := s.unstarted(ctx, p); len(ids) > 0 { // D-729: work is held up, so its owner and window hear of it
			st.Key, st.Actor = st.Key+"/blocked", ActorBlocked
			st.Text = fmt.Sprintf("项目 %s 现在不被服务，%d 个已受理或排队的需求开不了工：%s\n原因：%s\n处理好后自动开工，不需要重新提交。", p, len(ids), strings.Join(ids, "、"), clip(bad[p]))
		}
		out = append(out, st)
	}
	var stale []string
	_ = s.Global.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT key FROM meta WHERE key LIKE ?`, seenPrefix+"%")
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var k string
			if rs.Scan(&k) == nil {
				if _, ok := bad[strings.TrimPrefix(k, seenPrefix)]; !ok {
					stale = append(stale, k)
				}
			}
		}
		return rs.Err()
	})
	for _, k := range stale { // a project that passes again loses its first-seen time
		s.delMeta(ctx, k)
	}
	return out
}

// queued lists the open requirements of the project, which wait behind its check.
func (s Stalls) queued(ctx context.Context, project string) string {
	var ids []string
	_ = s.Work.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id FROM requirements WHERE id LIKE ? ORDER BY id`, "R-"+project+"-%")
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id string
			if rs.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		return rs.Err()
	})
	open := s.openOnly(ctx, ids)
	if len(open) == 0 {
		return ""
	}
	return "\n在它后面等着的需求：" + strings.Join(open, "、")
}

// reqOpen says whether requirement id is still being worked: it exists, is not
// dropped and is not merged. Unknown counts as open, so a read error never
// piles up another requirement.
func reqOpen(ctx context.Context, work *sqlite.DB, logf func(string, ...any), id string) (open bool) {
	err := work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM requirements r WHERE r.id = ?
			AND COALESCE(r.dropped_reason, '') = ''
			AND NOT (EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id) AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged'))
			AND NOT (r.flow = 'blueprint' AND COALESCE(json_extract(r.bp, '$.state'), '') IN ('done', 'dropped', 'rejected')))`, id).Scan(&open)
	})
	if err != nil {
		logf("failure routing: is %s open: %v", id, err)
		return true
	}
	return open
}
