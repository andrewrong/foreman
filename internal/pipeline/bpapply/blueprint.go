// Package bpapply is the database side of a blueprint requirement's machine
// (D-223): it applies an event through the state package and, in the same
// transaction, turns the effects that reach the owner into data (ask rows,
// notify_queue lines, window notes), and it cleans up dropped and merged
// requirements. Split out of lifecycle (C-03); lifecycle imports it, never the
// other way round.
package bpapply

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Blueprint runs the owner-facing side of a blueprint requirement (D-223): it
// applies an event through fx and, in the same transaction, turns the row's
// effects that reach the owner into data (an ask row, a notify_queue row), so
// the machine and what the owner was told cannot disagree. Starting sessions
// and runs stays with the scheduler.
type Blueprint struct {
	DB    *sqlite.DB
	Clock clock.Clock
	// Head returns the head commit of the requirement's branch; nil when the
	// caller cannot read it (owner_grant and handed_off continue then fail).
	Head func(ctx context.Context, reqID string) (string, error)
	// RemoteHead returns the head of the requirement's branch as the remote
	// sees it (D-318); nil when the remote cannot be asked.
	RemoteHead func(ctx context.Context, reqID string) (string, error)
	Release    string // the running foreman version, which a fault hand-off records (D-368)
}

// askReminder is when an unanswered hold ask is due for its reminder.
const askReminder = 24 * time.Hour

// ErrNotHandedOff is Continue of a requirement that is not handed off (D-223 4).
var ErrNotHandedOff = errors.New("the requirement is not handed off")

// Apply applies ev to the requirement and queues the owner-facing effects of
// the row it took.
func (b *Blueprint) Apply(ctx context.Context, reqID string, ev blueprint.Event) (blueprint.Outcome, error) {
	var out blueprint.Outcome
	err := b.DB.Write(ctx, func(tx *sql.Tx) (e error) {
		out, e = b.applyTx(ctx, tx, reqID, ev)
		return e
	})
	return out, err
}

// ApplyRun is the transition a finished run ends with: book, the run's row and
// its cost, lands first in the same transaction, so the cost guard, the asks and
// the notices count that run (D-642). A refused event rolls both back.
func (b *Blueprint) ApplyRun(ctx context.Context, reqID string, ev blueprint.Event, book func(tx *sql.Tx) error) (blueprint.Outcome, error) {
	var out blueprint.Outcome
	err := b.DB.Write(ctx, func(tx *sql.Tx) (e error) {
		if e = book(tx); e != nil {
			return e
		}
		out, e = b.applyTx(ctx, tx, reqID, ev)
		return e
	})
	return out, err
}

// ApplyWith is Apply plus work that must land with the transition or not at
// all: with runs inside the same transaction, after the row was taken (D-233:
// a crash cannot leave the transition applied and its run still open).
func (b *Blueprint) ApplyWith(ctx context.Context, reqID string, ev blueprint.Event, with func(tx *sql.Tx) error) (blueprint.Outcome, error) {
	var out blueprint.Outcome
	err := b.DB.Write(ctx, func(tx *sql.Tx) (e error) {
		if out, e = b.applyTx(ctx, tx, reqID, ev); e != nil {
			return e
		}
		return with(tx)
	})
	return out, err
}

func (b *Blueprint) applyTx(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event) (blueprint.Outcome, error) {
	before, err := fx.Load(ctx, tx, reqID)
	if err != nil {
		return blueprint.Outcome{}, err
	}
	if ev, err = b.completeEvent(ctx, tx, reqID, ev, before.PartIdx); err != nil {
		return blueprint.Outcome{}, err
	}
	prevEntered, err := enteredAt(ctx, tx, reqID)
	if err != nil {
		return blueprint.Outcome{}, err
	}
	out, err := fx.Apply(ctx, tx, reqID, ev)
	if err != nil {
		return out, err
	}
	now := b.Clock.Now().UTC().Format(TimeLayout)
	due := b.Clock.Now().Add(askReminder).UTC().Format(TimeLayout)
	if err := setDue(ctx, tx, reqID, b.Clock.Now(), out.Deadline); err != nil {
		return out, err
	}
	if err := setEntered(ctx, tx, reqID, before.State, out.To, prevEntered, b.Clock.Now()); err != nil {
		return out, err
	}
	if ev.Name == "check_pass" || ev.Name == "ci_pass" {
		if err := closeCheckFindings(ctx, tx, reqID); err != nil { // a fixed failure must not show in a later brief
			return out, err
		}
	}
	if err := endQuotaOutage(ctx, tx, reqID, ev); err != nil {
		return out, err
	}
	if ev.Name == "review_approve" {
		if err := closeReviewFindings(ctx, tx, reqID); err != nil {
			return out, err
		}
	}
	if before.State == blueprint.HandedOff && out.To != blueprint.HandedOff { // the retry button is moot once it left
		if _, err := tx.ExecContext(ctx, `UPDATE asks SET status = 'moot', closed_at = ? WHERE req_id = ? AND status = 'open'`, now, reqID); err != nil {
			return out, err
		}
		if err := state.CloseHandoff(ctx, tx, reqID, ev.Name == "new_release", guidanceOf(ctx), now); err != nil { // D-454: who settled it and why
			return out, err
		}
	}
	for _, e := range out.Effects {
		switch blueprint.EffectKind(e) {
		case blueprint.EffectData:
			if err := dataEffect(ctx, tx, e, reqID, before, out, ev, now, due); err != nil {
				return out, err
			}
		case blueprint.EffectMachine, blueprint.EffectExecutor: // Decide or bpexec carries these out
		default: // D-244: an effect nobody carries out is an error, never a skip
			return out, fmt.Errorf("%w: %q of %s", errNoHandler, e, out.RowID)
		}
	}
	if out.To == blueprint.Dropped {
		return out, b.afterDrop(ctx, tx, reqID, before.State, out.Machine.DropReason, now)
	}
	return out, nil
}

// afterDrop is what a dropped blueprint requirement leaves behind (D-261): the
// dropped_reason column the reconciler's cleanup keys on (it closes the pull
// request, deletes the remote branch and removes the session repository) and a
// notice to the owner.
func (b *Blueprint) afterDrop(ctx context.Context, tx *sql.Tx, reqID, step, reason, now string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE requirements SET dropped_reason = ? WHERE id = ? AND flow = 'blueprint'`, firstNonEmpty(reason, "dropped"), reqID); err != nil {
		return err
	}
	if err := queueNotice(ctx, tx, "cancelled", reqID, "需求 "+reqID+" 已取消（"+firstNonEmpty(reason, "dropped")+"）；PR 将被关闭、远程分支与会话仓库将被清理。", now); err != nil {
		return err
	}
	return queueDroppedOutcome(ctx, tx, reqID, step, firstNonEmpty(reason, "dropped"), now)
}

var errNoHandler = errors.New("blueprint: effect has no handler")

// dataEffect carries out one effect that writes rows (blueprint.EffectData).
func dataEffect(ctx context.Context, tx *sql.Tx, e, reqID string, before blueprint.Machine, out blueprint.Outcome, ev blueprint.Event, now, due string) error {
	switch e {
	case "alert_starved":
		return queueNotice(ctx, tx, "starved", reqID, reqID+" 排队超过 1 小时仍未派发（等待会话名额）", now)
	case "remind_owner":
		return queueNotice(ctx, tx, "remind", reqID, reqID+" 的询问还在等你回答（已超过 4 小时）\n你要做的：回答 Telegram 里那条带按钮的询问（点一个按钮即可）", now)
	case "create_owner_ask":
		return insertBlueprintAsk(ctx, tx, reqID, out.Machine, ev.Detail, now, due)
	case "force_ci_rerun":
		return forceQuotaRerun(ctx, tx, reqID)
	case "notify_ci_quota":
		return queueQuotaNotice(ctx, tx, reqID, now)
	case "add_findings:check":
		return addCheckFinding(ctx, tx, reqID, ev)
	case "add_findings":
		return addReviewFindings(ctx, tx, reqID, ev)
	case "inject_denial":
		return addDenialFinding(ctx, tx, reqID, ev)
	case "close_findings": // D-713: they were judged against the replaced text
		if err := closeReviewFindings(ctx, tx, reqID); err != nil {
			return err
		}
		return closeCheckFindings(ctx, tx, reqID)
	case "swap_part_spec":
		return swapPartSpec(ctx, tx, reqID, out.Machine.PartIdx)
	case "notify_handoff":
		if err := queueNotice(ctx, tx, "handoff", reqID, handoffMessage(reqID, before, out, ev), now); err != nil {
			return err
		}
		if err := queueHandoffOutcome(ctx, tx, reqID, before, out, ev, now); err != nil {
			return err
		}
		if err := leaveFaultNote(ctx, tx, reqID, before, out, ev, now); err != nil { // D-384
			return err
		}
		if out.To == blueprint.HandedOff { // D-248: the ask names why, as the notice does
			return insertBlueprintAsk(ctx, tx, reqID, out.Machine, failureOf(ev, out.Machine)+"\n"+state.CutFailure(reasonText(ev), 600), now, due)
		}
		return nil
	}
	return fmt.Errorf("%w: %q", errNoHandler, e)
}

// setDue records when the wait bound of the machine's new state ends
// (bp.due_at, empty when the state has no bound); bpexec sends deadline_passed
// from it, so a restarted foreman keeps every deadline.
func setDue(ctx context.Context, tx *sql.Tx, reqID string, now time.Time, bound time.Duration) error {
	at := ""
	if bound > 0 {
		at = now.Add(bound).UTC().Format(TimeLayout)
	}
	_, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_set(bp, '$.due_at', ?) WHERE id = ? AND flow = 'blueprint'`, at, reqID)
	return err
}

func queueNotice(ctx context.Context, tx *sql.Tx, kind, reqID, msg, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES (?, ?, ?, ?, ?)`,
		kind, reqID, reqID, msg, now)
	return err
}

// handoffMessage is the owner's note when a requirement is handed off (D-223
// 4): what was done, what failed and the failure output as it came.
func handoffMessage(reqID string, before blueprint.Machine, out blueprint.Outcome, ev blueprint.Event) string {
	m := out.Machine
	var sb strings.Builder
	fmt.Fprintf(&sb, "需求 %s 已转人工接手（卡在 %s，规则 %s）。\n", reqID, before.State, out.RowID)
	done := "已完成：分支 " + firstNonEmpty(m.Branch, "（未记录）") + " 保留"
	if head := firstNonEmpty(m.HandoffHead, ev.Head); head != "" {
		done += "，head " + head
	}
	done += fmt.Sprintf("；coder 共 %d 回合，修复 %d/%d 轮", m.Turns, m.RepairRounds, blueprint.RepairCap)
	fmt.Fprintf(&sb, "%s，累计费用 $%.2f。\n", done, m.CostTotal())
	fmt.Fprintf(&sb, "失败：%s", failureOf(ev, m))
	if why := reasonText(ev); why != "" {
		fmt.Fprintf(&sb, "\n失败原因：\n%s", why)
	}
	if m.HandoffPublished { // D-741: the reason above says what to do
		return sb.String()
	}
	sb.WriteString("\n处理：在该分支上手工修好并推送后执行 foreman continue " + reqID + "；分支没动也可以执行，foreman 会带着上面的失败原因重新修一轮；或让 foreman 放弃该需求。")
	return sb.String()
}

func failureOf(ev blueprint.Event, m blueprint.Machine) string {
	name := map[string]string{
		"check_fail": "check 未通过", "review_changes": "评审要求修改", "ci_fail": "CI 未通过", "merge_conflict": "合并冲突", "merge_back_conflict": "合并回需求分支冲突",
		"bad_result": "会话结果无效", "infra": "基础设施故障", "silent": "会话无响应", "coder_env_blocked": "运行环境受阻",
		"access_request": "访问申请次数用尽", "ci_progress": "CI 迟迟不结束", "base_moved": "基线反复前进", "dep_dropped": "依赖的需求已放弃",
		"deadline_passed": "等待超时", "needs_action": "需要人工处理",
		"foreman_defect": "会话报告 foreman 缺陷", "spec_conflict": "会话报告规格冲突", "unexpected": "出现表中没有的事件",
	}[ev.Name]
	if name == "" {
		name = ev.Name
	}
	if ev.Signature != "" {
		name += "（失败签名 " + ev.Signature + "）"
	}
	return name
}

// holdAsk is the owner ask of a hold: the item, the Chinese text and the
// options. The option ids are the ones the resume and cancel commands know:
// resume continues, drop gives the requirement up.
type holdAsk struct {
	h, what, changes string
	options          []map[string]string
	recommended      string
}

func askFor(m blueprint.Machine, detail string) holdAsk {
	opt := func(id, label, effect string) map[string]string {
		return map[string]string{"id": id, "label": label, "effect": effect}
	}
	drop := opt("drop", "放弃该需求", "需求置为 dropped，并关闭 PR、删除远程分支")
	if m.State == blueprint.Waiting && m.Reason == "access" { // B31: the coder asked for access it does not have
		return holdAsk{h: "H6", what: fmt.Sprintf("coder 申请额外访问权限（第 %d/%d 次）：%s", m.Counters["access_requests"], blueprint.Cap("access_requests"), firstNonEmpty(detail, "（coder 未附说明）")),
			changes: "选批准则同一会话接着做；选拒绝则把拒绝告知 coder 后同一会话接着做；不回答则到期后交接",
			options: []map[string]string{opt("grant", "批准访问", "同一会话接着做"), opt("deny", "拒绝访问", "告知 coder 被拒绝，同一会话接着做")}, recommended: "deny"}
	}
	if m.State == blueprint.HandedOff { // D-243: the button of the hand-off notice
		if m.Fault != "" {
			return holdAsk{h: "H5", what: "foreman 自身故障，开发会话处理中。失败原因：" + firstNonEmpty(detail, "（未记录）") + "\n你要做的：无需操作（不用点按钮；修复后的新版本上线会自动重试，点“继续”只是提前重试）",
				changes: "开发会话修复后用 foreman continue 继续；foreman cancel 放弃",
				options: []map[string]string{opt("retry", "继续", "再修一轮"), drop}, recommended: "retry"}
		}
		if m.HandoffPublished { // D-741
			return holdAsk{h: "H5", what: "需求已转人工接手。" + firstNonEmpty(detail, model.PublishedRefusalPrefix) + "\n你要做的：分支改写好后点“已改写，继续”；或点“放弃”。",
				changes: "选继续：foreman 取改写后的分支重跑 CI 与门禁，不派 coder；分支没改写会再次停下。选放弃则需求结束",
				options: []map[string]string{opt("retry", "已改写，继续", "重跑 CI 与门禁"), drop}, recommended: "retry"}
		}
		return holdAsk{h: "H5", what: fmt.Sprintf("需求已转人工接手（修复 %d/%d 轮）。失败原因：%s\n点“重试”让 foreman 带着失败原因再修一轮；也可以放弃。\n你要做的：点“重试”或“放弃”其中一个按钮（需求本身的问题，需要你定）", m.RepairRounds, blueprint.RepairCap, firstNonEmpty(detail, "（未记录）")),
			changes: "选重试：分支没动也接受，修复轮重新计数；选放弃则需求结束",
			options: []map[string]string{opt("retry", "重试", "再修一轮"), drop}, recommended: "retry"}
	}
	switch m.Hold {
	case "cost":
		next := m.RaisedCap()
		return holdAsk{h: "H4", what: fmt.Sprintf("费用熔断：需求累计费用 $%.2f 已超过上限 $%.2f（所有模型会话合计，修复轮 %d/%d）。", m.CostTotal(), m.CostCap, m.RepairRounds, blueprint.RepairCap),
			changes: fmt.Sprintf("选“提高上限”把上限提到 $%.2f 后继续；选放弃则需求结束", next),
			options: []map[string]string{opt("raise", fmt.Sprintf("提高上限到 $%.2f", next), "继续被费用拦下的会话"), drop}, recommended: "raise"}
	case "review":
		return holdAsk{h: "H5", what: fmt.Sprintf("评审结果无效：reviewer 的结果连续 %d 次无法使用（修复轮 %d/%d，累计费用 $%.2f）。", blueprint.Cap("bad_result"), m.RepairRounds, blueprint.RepairCap, m.CostTotal()),
			changes: "选继续则重新启动 reviewer（计数清零）；选放弃则需求结束",
			options: []map[string]string{opt("resume", "继续评审", "重新启动 reviewer"), drop}, recommended: "resume"}
	case "env":
		return holdAsk{h: "H7", what: fmt.Sprintf("运行环境受阻（第 %d/%d 次）：coder 报告环境问题而不是代码问题，不算修复轮。命令与错误：%s", m.Counters["env_blocks"], blueprint.Cap("env_blocks"), firstNonEmpty(detail, "（coder 未附说明）")),
			changes: "环境修好后选继续，同一会话接着做；选放弃则需求结束",
			options: []map[string]string{opt("resume", "环境已修好，继续", "同一会话接着做"), drop}, recommended: "resume"}
	case "privacy": // D-709: two answers, no drop button
		real := opt(OptionMarkReal, "是真的，删掉", "coder 改写提交去掉")
		if what, ok := strings.CutPrefix(detail, model.MarkTooManyPrefix); ok {
			return holdAsk{h: "H6", what: what, changes: "这次不提供放行，原因见上。选删掉：coder 改写提交，去掉或减少标记处", options: []map[string]string{real, drop}, recommended: OptionMarkReal}
		}
		fake := opt(OptionMarkOK, "是假的，放行", "这几行按现在的内容放行")
		fake["undo"] = OptionMarkReal // D-720
		return holdAsk{h: "H6", what: strings.TrimPrefix(detail, model.MarkAskPrefix), changes: "放行只能点 Telegram 按钮。选放行：记住这几行（仅本项目、仅现在的内容），不再询问，合并之前还可以改答“是真的”；选删掉：coder 改写提交去掉它们",
			options: []map[string]string{fake, real}, recommended: OptionMarkReal}
	case "guardrail": // D-039: the diff touches a path only the owner may approve (H6)
		return holdAsk{h: "H6", what: fmt.Sprintf("改动触及护栏路径，合并前需要你批准：%s", firstNonEmpty(detail, "（未记录命中的路径）")),
			changes: "选批准则按当前分支 head 合并，之后分支 head 变了会再次询问；选放弃则需求结束",
			options: []map[string]string{opt("grant", "批准合并", "按当前分支 head 放行"), drop}, recommended: "grant"}
	case "turns":
		return holdAsk{h: "H5", what: fmt.Sprintf("coder 已用 %d 回合，达到上限 %d；修复轮 %d/%d，累计费用 $%.2f。", m.Turns, m.TurnCeiling, m.RepairRounds, blueprint.RepairCap, m.CostTotal()),
			changes: fmt.Sprintf("选继续再放 %d 回合；选放弃则需求结束（需求偏大时可放弃后拆分重提）", blueprint.TurnStep),
			options: []map[string]string{opt("resume", fmt.Sprintf("再给 %d 回合", blueprint.TurnStep), "同一会话接着做"), drop}, recommended: "resume"}
	}
	return holdAsk{h: "H5", what: fmt.Sprintf("需求在 %s 状态等待决定（修复轮 %d/%d，累计费用 $%.2f）。", m.Hold, m.RepairRounds, blueprint.RepairCap, m.CostTotal()),
		changes: "你回答之前不会有变化",
		options: []map[string]string{opt("grant", "批准", "按当前分支 head 放行"), drop}, recommended: "grant"}
}

func projectOf(reqID string) string {
	s := strings.TrimPrefix(reqID, "R-")
	if i := strings.LastIndex(s, "-"); i > 0 {
		return s[:i]
	}
	return s
}

func insertBlueprintAsk(ctx context.Context, tx *sql.Tx, reqID string, m blueprint.Machine, detail, now, due string) error {
	a := askFor(m, detail)
	project := projectOf(reqID)
	var n int
	if err := tx.QueryRowContext(ctx, `INSERT INTO id_seq (name, next) VALUES (?, 2)
		ON CONFLICT (name) DO UPDATE SET next = next + 1 RETURNING next - 1`, "ask:"+project).Scan(&n); err != nil {
		return err
	}
	opts, err := json.Marshal(a.options)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked,
		options, recommended, status, sent_at, deadline) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'open', ?, ?)`,
		fmt.Sprintf("Q-%s-%d", project, n), reqID, a.h, reqID, a.what, a.changes, "蓝图状态机 hold_"+m.Hold,
		string(opts), a.recommended, now, due)
	return err
}

// OwnerAnswer is the owner's tap on a hold ask of a blueprint requirement:
// the option becomes the machine's owner_* event and the ask is closed in the
// same transaction. It may open the next ask (a continue that finds the cost
// over its cap, B100).
func (b *Blueprint) OwnerAnswer(ctx context.Context, reqID, askID, option string) error {
	if err := b.checkFlow(ctx, reqID); err != nil {
		return err
	}
	var retryHead string // read before the write transaction: it may ask the remote (D-318)
	if option == "retry" {
		var herr error
		if retryHead, herr = b.continueHead(ctx, reqID); herr != nil {
			return herr
		}
	}
	var grantAt string // the head a guardrail grant approves, read before the write transaction (D-624)
	var grantErr error
	if option == "grant" {
		grantAt, grantErr = b.grantHead(ctx, reqID)
	}
	return b.DB.Write(ctx, func(tx *sql.Tx) error {
		var opts string
		err := tx.QueryRowContext(ctx, `SELECT options FROM asks WHERE id = ? AND req_id = ? AND status = 'open'`, askID, reqID).Scan(&opts)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("ask %s of %s is not open", askID, reqID)
		}
		if err != nil {
			return err
		}
		var list []struct{ ID string }
		if err := json.Unmarshal([]byte(opts), &list); err != nil {
			return err
		}
		if !hasOption(list, option) {
			return fmt.Errorf("%q is not an option of ask %s", option, askID)
		}
		m, err := fx.Load(ctx, tx, reqID)
		if err != nil {
			return err
		}
		ev := blueprint.Event{Name: "owner_continue"}
		switch option {
		case "drop":
			ev = blueprint.Event{Name: "owner_drop", Reason: "owner answered drop to " + askID}
		case OptionMarkOK:
			ev = blueprint.Event{Name: model.EventOwnerMarkOK}
		case OptionMarkReal:
			if ev, err = markRealEvent(ctx, tx, askID); err != nil {
				return err
			}
		case "deny":
			ev = blueprint.Event{Name: "access_denied"}
		case "raise":
			ev = blueprint.Event{Name: "owner_raise_cost", Amount: m.RaisedCap()}
		case "grant":
			if m.State == blueprint.Waiting {
				ev = blueprint.Event{Name: "access_granted"}
				break
			}
			if grantErr != nil {
				return grantErr
			}
			ev = blueprint.Event{Name: "owner_grant", Head: grantAt}
		case "retry": // the button of a hand-off notice (D-243)
			ev = blueprint.Event{Name: "owner_continue", Head: retryHead}
		}
		if _, err := b.applyTx(ctx, tx, reqID, ev); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE asks SET status = 'answered', answer = ?, guidance = NULLIF(?, ''), closed_at = ? WHERE id = ?`, option, guidanceOf(ctx), b.Clock.Now().UTC().Format(TimeLayout), askID)
		return err
	})
}

func hasOption(list []struct{ ID string }, id string) bool {
	for _, o := range list {
		if o.ID == id {
			return true
		}
	}
	return false
}

// ErrLegacyFlow tells a caller that the requirement is not on the blueprint
// flow: the legacy flow was removed, nothing drives such a row (D-262).
var ErrLegacyFlow = fx.ErrWrongFlow

// ErrNoRequirement is returned for an id that names no requirement.
var ErrNoRequirement = fx.ErrNoRequirement

// checkFlow is nil for a blueprint requirement and ErrLegacyFlow for any other.
func (b *Blueprint) checkFlow(ctx context.Context, reqID string) error {
	if b == nil {
		return errors.New("lifecycle: no blueprint flow is wired")
	}
	return b.DB.Read(ctx, func(tx *sql.Tx) error {
		_, err := fx.Load(ctx, tx, reqID)
		return err
	})
}

// Stats is what a blueprint requirement records for the statistics (D-223 7).
type Stats struct {
	Kind         string
	Layers       int
	EstLines     int
	Large        bool
	Turns        int
	RepairRounds int
	Waivers      int
	Cost         float64
	CostByRole   map[string]float64
}

// Stats reads the draft's sizing (requirements.spec $.sizing) and the machine's
// counters.
func (b *Blueprint) Stats(ctx context.Context, reqID string) (Stats, error) {
	var s Stats
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		m, err := fx.Load(ctx, tx, reqID)
		if err != nil {
			return err
		}
		var large sql.NullBool
		var kind sql.NullString
		var layers, lines sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT json_extract(spec, '$.sizing.kind'), json_extract(spec, '$.sizing.layers'),
			json_extract(spec, '$.sizing.est_lines'), json_extract(spec, '$.sizing.large') FROM requirements WHERE id = ?`, reqID).
			Scan(&kind, &layers, &lines, &large); err != nil {
			return err
		}
		s = Stats{Kind: kind.String, Layers: int(layers.Int64), EstLines: int(lines.Int64), Large: large.Bool, Turns: m.Turns,
			RepairRounds: m.RepairRounds, Waivers: len(m.Waivers), Cost: m.CostTotal(), CostByRole: m.CostByRole}
		return nil
	})
	return s, err
}

// Line is Stats as one Chinese line for foreman status.
func (s Stats) Line() string {
	roles := make([]string, 0, len(s.CostByRole))
	for r, c := range s.CostByRole {
		roles = append(roles, fmt.Sprintf("%s $%.2f", r, c))
	}
	sort.Strings(roles)
	return fmt.Sprintf("规模 %s/%d 层/约 %d 行；coder %d 回合，修复 %d 轮，豁免 %d 条；费用 $%.2f（%s）",
		s.Kind, s.Layers, s.EstLines, s.Turns, s.RepairRounds, s.Waivers, s.Cost, strings.Join(roles, "，"))
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// EventOf is the machine's event for a stage's finish event: the name is the
// same, the facts the owner is told travel along.
func EventOf(ev model.Event) blueprint.Event {
	b := blueprint.Event{Name: ev.Name, Head: ev.Head, Detail: ev.Detail, Turns: ev.Usage.Turns, FailingTests: ev.FailingTests, LogTail: ev.LogTail, Conflict: ev.Conflict, Published: strings.HasPrefix(ev.Detail, model.PublishedRefusalPrefix), BaseRed: ev.BaseRed, CIQuota: ev.CIQuota, Mechanical: ev.Mechanical}
	for _, f := range ev.Findings {
		b.Findings = append(b.Findings, blueprint.Finding{Severity: f.Severity, Path: f.Path, Line: f.Line, Problem: f.Problem, CloseWhen: f.CloseWhen})
	}
	return b
}

// reasonText is what the hand-off notice tells the owner about the failure:
// the reviewer's items when there are some (Detail then holds only the
// result parser's truncation notes), else the failure output, redacted and
// short (D-244).
func reasonText(ev blueprint.Event) string {
	var sb strings.Builder
	for i, f := range ev.Findings {
		if i == 5 {
			fmt.Fprintf(&sb, "…还有 %d 条（见 foreman status）\n", len(ev.Findings)-i)
			break
		}
		fmt.Fprintf(&sb, "- [%s] %s:%d %s\n", f.Severity, f.Path, f.Line, f.Problem)
	}
	if sb.Len() == 0 {
		sb.WriteString(firstNonEmpty(ev.Detail, ev.LogTail)) // a check failure carries its report in the log tail
	}
	if sb.Len() == 0 { // a gate failure has no Detail: the failing tests and the log tail are its output (D-265)
		if len(ev.FailingTests) > 0 {
			sb.WriteString("failing: " + strings.Join(ev.FailingTests, ", ") + "\n")
		}
	}
	return state.CutFailure(state.Redact(strings.TrimSpace(sb.String())), 1500)
}

// Cancel is `foreman cancel` of a blueprint requirement (D-240): the machine's
// owner_drop (B99) in one transaction with the end of its work. Runs it has
// open are marked for the reconciler to kill, the way kill_run does for a step
// (a started one killing, one that never started killed), and its open asks are
// closed. A requirement that is already over returns blueprint.ErrNotApplicable
// a legacy one ErrLegacyFlow and an unknown id ErrNoRequirement.
func (b *Blueprint) Cancel(ctx context.Context, reqID string) error {
	if err := b.checkFlow(ctx, reqID); err != nil {
		return err
	}
	_, err := b.ApplyWith(ctx, reqID, blueprint.Event{Name: "owner_drop", Reason: "cancelled by the development session"}, func(tx *sql.Tx) error {
		if err := killRuns(ctx, tx, reqID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE asks SET status = 'answered', answer = 'drop', closed_at = ? WHERE req_id = ? AND status = 'open'`, b.Clock.Now().UTC().Format(TimeLayout), reqID)
		return err
	})
	return err
}

// sharedHandoff returns another requirement whose open hand-off carries the
// signature (D-382): the same failure on an unrelated requirement is foreman's
// own problem, not the code's. Empty when there is none.
func sharedHandoff(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event) (string, error) {
	if ev.Name != "check_fail" || ev.Signature == "" {
		return "", nil
	}
	var id string
	err := tx.QueryRowContext(ctx, `SELECT r.id FROM requirements r, json_each(r.bp, '$.signatures') s
		WHERE r.id != ? AND json_extract(r.bp, '$.state') = 'handed_off' AND s.value = ?
		ORDER BY r.id LIMIT 1`, reqID, ev.Signature).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
