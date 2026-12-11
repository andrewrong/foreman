package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// EditTTL is how long a config proposal waits for the owner's tap; after that
// nothing changes and the proposer is told (D-377).
const EditTTL = 24 * time.Hour

// editState is one proposal on disk (keeper/configedits/<id>.json): the
// proposer reads the outcome from it (`foreman config proposal <id>`).
type editState struct {
	ID      string        `json:"id"`
	Edit    services.Edit `json:"edit"`
	Ask     ask.Ask       `json:"ask"`
	Sent    bool          `json:"sent"`
	Phase   string        `json:"phase"` // asking, applying, done
	Outcome string        `json:"outcome,omitempty"`
	At      time.Time     `json:"at"`
}

// EditAudit is one line of keeper/config-edits.jsonl: who proposed, who
// approved, what happened (D-377).
type EditAudit struct {
	Time     time.Time `json:"time"`
	ID       string    `json:"id"`
	Step     string    `json:"step"` // proposed, approved, written, applied, rolled-back, rejected, expired, invalid
	Service  string    `json:"service"`
	Key      string    `json:"key"`
	Value    string    `json:"value"`
	Proposer string    `json:"proposer"`
	Approver string    `json:"approver,omitempty"`
	Detail   string    `json:"detail,omitempty"`
}

func (k *Keeper) editsDir() string { return filepath.Join(k.Home, "keeper", "configedits") }
func (k *Keeper) servicesFile() string {
	return filepath.Join(k.Home, "config", "services.toml")
}

func (k *Keeper) saveEdit(st editState) {
	_ = os.MkdirAll(k.editsDir(), 0o700)
	raw, _ := json.Marshal(st)
	_ = writeAtomic(filepath.Join(k.editsDir(), st.ID+".json"), raw)
}

// writeAtomic replaces p through a temporary file in its directory.
func writeAtomic(p string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(f.Name(), 0o600)
	}
	if werr != nil {
		os.Remove(f.Name())
		return werr
	}
	return os.Rename(f.Name(), p)
}

func (k *Keeper) audit(st editState, step, approver, detail string) {
	a := EditAudit{Time: k.Clock.Now(), ID: st.ID, Step: step, Service: st.Edit.Service, Key: st.Edit.Key,
		Value: st.Edit.Value, Proposer: st.Edit.Proposer, Approver: approver, Detail: detail}
	raw, _ := json.Marshal(a)
	_ = os.MkdirAll(filepath.Join(k.Home, "keeper"), 0o700)
	if f, err := os.OpenFile(filepath.Join(k.Home, "keeper", "config-edits.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		_, _ = f.Write(append(raw, '\n'))
		f.Close()
	}
}

// EditOutcome is the phase (asking, applying, done) and outcome (applied,
// rolled-back, rejected, expired, "invalid: why", ...) of proposal id; ok is
// false when the keeper has not seen it.
func EditOutcome(home, id string) (phase, outcome string, ok bool) {
	raw, err := os.ReadFile(filepath.Join(home, "keeper", "configedits", id+".json"))
	if err != nil {
		return "", "", false
	}
	var st editState
	if json.Unmarshal(raw, &st) != nil {
		return "", "", false
	}
	return st.Phase, st.Outcome, true
}

func (k *Keeper) endEdit(st editState, outcome, step, approver, detail, notice string) {
	st.Phase, st.Outcome = "done", outcome
	k.saveEdit(st)
	k.audit(st, step, approver, detail)
	if notice != "" {
		k.notify("%s", notice)
	}
}

func editLabel(e services.Edit) string {
	return fmt.Sprintf("%s 的 %s = %s", e.Service, e.Key, e.Value)
}

// openEdit validates a proposal and, if it holds, asks the owner. Nothing in
// the declaration changes here.
func (k *Keeper) openEdit(ctx context.Context, r Request, m map[string]*services.Service) {
	e := *r.Edit
	st := editState{ID: r.ID, Edit: e, Phase: "asking", At: k.Clock.Now()}
	k.audit(st, "proposed", "", e.Reason)
	invalid := func(why string) {
		k.endEdit(st, "invalid: "+why, "invalid", "", why, fmt.Sprintf("keeper：配置提议 %s（%s，提议人 %s）被拒绝：%s", r.ID, editLabel(e), e.Proposer, why))
	}
	if r.ID == "" || strings.ContainsAny(r.ID, "/|\n") {
		invalid("提议没有合法的 id")
		return
	}
	if err := e.Validate(); err != nil {
		invalid(err.Error())
		return
	}
	s := m[e.Service]
	switch {
	case s == nil:
		invalid("没有声明的服务 " + e.Service)
		return
	case s.Way == "docker" || s.External():
		invalid("服务 " + e.Service + " 不是由 keeper 直接启动的主机服务，不接受配置提议")
		return
	}
	before, err := os.ReadFile(k.servicesFile())
	if err != nil {
		invalid(err.Error())
		return
	}
	after, err := services.ApplyEdit(string(before), e)
	if err == nil {
		err = services.CheckEdit(k.Home, string(before), after, e)
	}
	if err == nil && after == string(before) {
		err = fmt.Errorf("提议的值与现状相同")
	}
	if err == nil && k.CheckServices != nil {
		err = k.CheckServices(ctx, []byte(after))
	}
	if err != nil {
		invalid(err.Error())
		return
	}
	st.Ask = EditAsk(st.ID, e)
	if err := st.Ask.Validate(); err != nil {
		invalid("询问无效：" + err.Error())
		return
	}
	k.saveEdit(st)
}

// EditAsk is the owner's question for a proposal: category B, apply or reject,
// reject recommended (every change needs the owner's tap, D-377).
func EditAsk(id string, e services.Edit) ask.Ask {
	why := strings.TrimSpace(e.Reason)
	if len([]rune(why)) > 300 {
		why = string([]rune(why)[:300]) + "…"
	}
	return ask.Ask{
		ID: "keeper-config-" + id, HItem: "keeper", Subject: e.Service, Category: "B",
		Title:       fmt.Sprintf("要修改 %s 的配置 %s 吗？", e.Service, e.Key),
		Situation:   fmt.Sprintf("提议人 %s 想把服务 %s 的 %s 改成 %s。理由：%s", e.Proposer, e.Service, e.Key, e.Value, why),
		What:        fmt.Sprintf("修改 config/services.toml 中服务 %s 的 %s = %s", e.Service, e.Key, e.Value),
		Changes:     "选应用：keeper 先备份 services.toml，改写这一项，重启该服务并做健康检查；不健康则自动恢复旧文件并再次重启，并告诉你。选拒绝：什么都不改，并告知提议人",
		Checked:     "配置文件语法、foreman config check、该键在允许范围内（非密钥的单行标量）",
		Recommended: "reject",
		Options: []ask.Option{
			{ID: "apply", Label: "应用并重启", Effect: "改写 services.toml 的这一项，重启服务，健康检查不过则恢复原文件"},
			{ID: "reject", Label: "拒绝", Effect: "不改任何东西，告知提议人"},
		},
	}
}

// processEdits sends the open questions, acts on answers and finishes the
// restarts that waited for a drain (rs: what Advance reported this poll). It
// reports whether services.toml changed.
func (k *Keeper) processEdits(ctx context.Context, rs []Result) (changed bool) {
	ents, _ := os.ReadDir(k.editsDir())
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	for _, e := range ents {
		var st editState
		raw, err := os.ReadFile(filepath.Join(k.editsDir(), e.Name()))
		if err != nil || json.Unmarshal(raw, &st) != nil || st.Phase == "done" {
			continue
		}
		switch st.Phase {
		case "applying":
			for _, res := range rs {
				if res.Service == st.Edit.Service {
					k.finishApply(ctx, st, res)
					changed = true
				}
			}
		case "asking":
			changed = k.answerEdit(ctx, st) || changed
		}
	}
	return changed
}

func (k *Keeper) answerEdit(ctx context.Context, st editState) bool {
	if k.Owner == nil {
		k.endEdit(st, "invalid: keeper 没有联系 owner 的通道", "invalid", "", "no owner channel", fmt.Sprintf("keeper：配置提议 %s（%s）无法询问 owner，未改动", st.ID, editLabel(st.Edit)))
		return false
	}
	if !st.Sent {
		if err := k.Owner.Ask(ctx, st.Ask); err != nil {
			return false // foremand down: try again next poll
		}
		st.Sent = true
		k.saveEdit(st)
	}
	ans, err := k.Owner.Answer(ctx, st.Ask.ID)
	if err != nil {
		return false
	}
	switch {
	case ans == "" && k.Clock.Now().Sub(st.At) > EditTTL:
		k.endEdit(st, "expired", "expired", "", "no answer within "+EditTTL.String(),
			fmt.Sprintf("keeper：配置提议 %s（%s，提议人 %s）超过 %s 没有回答，已作废，没有改动", st.ID, editLabel(st.Edit), st.Edit.Proposer, EditTTL))
	case ans == "":
	case ans == "apply":
		return k.applyEdit(ctx, st)
	default:
		k.endEdit(st, "rejected", "rejected", "owner", "", fmt.Sprintf("keeper：配置提议 %s（%s，提议人 %s）已被 owner 拒绝，没有改动", st.ID, editLabel(st.Edit), st.Edit.Proposer))
	}
	return false
}

// applyEdit is the owner's yes: back up, write, restart. The restart keeps the
// release (a bad config must not move the version).
func (k *Keeper) applyEdit(ctx context.Context, st editState) bool {
	k.audit(st, "approved", "owner", "")
	fail := func(why string) bool {
		k.endEdit(st, "failed: "+why, "failed", "owner", why, fmt.Sprintf("keeper：配置提议 %s（%s）没有应用：%s", st.ID, editLabel(st.Edit), why))
		return false
	}
	cur, err := os.ReadFile(k.servicesFile())
	if err != nil {
		return fail(err.Error())
	}
	after, err := services.ApplyEdit(string(cur), st.Edit)
	if err == nil {
		err = services.CheckEdit(k.Home, string(cur), after, st.Edit)
	}
	if err == nil && k.CheckServices != nil {
		err = k.CheckServices(ctx, []byte(after))
	}
	if err != nil {
		return fail("文件在提议之后变了，不再适用：" + err.Error())
	}
	bdir := filepath.Join(k.editsDir(), "backups")
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		return fail(err.Error())
	}
	if err := writeAtomic(filepath.Join(bdir, st.ID+"-services.toml"), cur); err != nil {
		return fail("备份失败：" + err.Error())
	}
	if err := writeAtomic(k.servicesFile(), []byte(after)); err != nil {
		return fail("写入失败：" + err.Error())
	}
	k.audit(st, "written", "owner", "")
	m, err := k.Services()
	s := m[st.Edit.Service]
	if err != nil || s == nil {
		k.restoreEdit(st)
		return fail("写入后的配置读不出该服务，已恢复原文件")
	}
	res := k.Dep.RestartKeep(ctx, s)
	if res.Result == ResultDraining {
		st.Phase = "applying"
		k.saveEdit(st)
		return true
	}
	k.finishApply(ctx, st, res)
	return true
}

func (k *Keeper) restoreEdit(st editState) bool {
	b, err := os.ReadFile(filepath.Join(k.editsDir(), "backups", st.ID+"-services.toml"))
	return err == nil && writeAtomic(k.servicesFile(), b) == nil
}

// finishApply judges the restart: settled means done; anything else restores
// the backup and restarts on it.
func (k *Keeper) finishApply(ctx context.Context, st editState, res Result) {
	if res.Result == ResultOK {
		k.endEdit(st, "applied", "applied", "owner", res.Detail,
			fmt.Sprintf("keeper：配置提议 %s 已应用：%s（提议人 %s，已重启并通过健康检查）", st.ID, editLabel(st.Edit), st.Edit.Proposer))
		return
	}
	why := res.Detail
	if why == "" {
		why = string(res.Result)
	}
	if !k.restoreEdit(st) {
		k.endEdit(st, "failed: "+why, "failed", "owner", why, fmt.Sprintf("keeper：配置提议 %s 重启未通过（%s），且无法恢复备份，请立即检查 config/services.toml（备份在 keeper/configedits/backups）", st.ID, why))
		return
	}
	if m, err := k.Services(); err == nil && m[st.Edit.Service] != nil {
		k.Dep.Restart(ctx, m[st.Edit.Service])
	}
	k.endEdit(st, "rolled-back", "rolled-back", "owner", why,
		fmt.Sprintf("keeper：配置提议 %s（%s）重启后没有通过健康检查（%s），已恢复原 services.toml 并重新启动服务", st.ID, editLabel(st.Edit), why))
}
