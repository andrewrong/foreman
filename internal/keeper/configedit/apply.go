package configedit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// Process sends the open questions, acts on answers and finishes the
// restarts that waited for a drain (rs: what Advance reported this poll). It
// reports whether services.toml changed.
func (ed *Editor) Process(ctx context.Context, rs []Result) (changed bool) {
	ents, _ := os.ReadDir(ed.editsDir())
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	for _, e := range ents {
		var st state
		raw, err := os.ReadFile(filepath.Join(ed.editsDir(), e.Name()))
		if err != nil || json.Unmarshal(raw, &st) != nil || st.Phase == "done" {
			continue
		}
		switch st.Phase {
		case "applying":
			for _, res := range rs {
				if res.Service == st.Edit.Service {
					ed.finishApply(ctx, st, res)
					changed = true
				}
			}
		case "asking":
			changed = ed.answerEdit(ctx, st) || changed
		}
	}
	return changed
}

func (ed *Editor) answerEdit(ctx context.Context, st state) bool {
	if ed.Owner == nil {
		ed.endEdit(st, "invalid: keeper 没有联系 owner 的通道", "invalid", "", "no owner channel", fmt.Sprintf("keeper：配置提议 %s（%s）无法询问 owner，未改动", st.ID, editLabel(st.Edit)))
		return false
	}
	if !st.Sent {
		if err := ed.Owner.Ask(ctx, st.Ask); err != nil {
			return false // foremand down: try again next poll
		}
		st.Sent = true
		ed.saveEdit(st)
	}
	ans, err := ed.Owner.Answer(ctx, st.Ask.ID)
	if err != nil {
		return false
	}
	switch {
	case ans == "" && ed.Clock.Now().Sub(st.At) > TTL:
		ed.endEdit(st, "expired", "expired", "", "no answer within "+TTL.String(),
			fmt.Sprintf("keeper：配置提议 %s（%s，提议人 %s）超过 %s 没有回答，已作废，没有改动", st.ID, editLabel(st.Edit), st.Edit.Proposer, TTL))
	case ans == "":
	case ans == "apply":
		return ed.applyEdit(ctx, st)
	default:
		ed.endEdit(st, "rejected", "rejected", "owner", "", fmt.Sprintf("keeper：配置提议 %s（%s，提议人 %s）已被 owner 拒绝，没有改动", st.ID, editLabel(st.Edit), st.Edit.Proposer))
	}
	return false
}

// applyEdit is the owner's yes: back up, write, restart. The restart keeps the
// release (a bad config must not move the version).
func (ed *Editor) applyEdit(ctx context.Context, st state) bool {
	ed.audit(st, "approved", "owner", "")
	fail := func(why string) bool {
		ed.endEdit(st, "failed: "+why, "failed", "owner", why, fmt.Sprintf("keeper：配置提议 %s（%s）没有应用：%s", st.ID, editLabel(st.Edit), why))
		return false
	}
	if st.Edit.Move != "" {
		return ed.applyMove(ctx, st, fail)
	}
	plan, err := ed.planEdit(ctx, st.Edit)
	if err != nil {
		return fail("文件在提议之后变了，不再适用：" + err.Error())
	}
	st.Target = plan.target
	bdir := filepath.Join(ed.editsDir(), "backups")
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		return fail(err.Error())
	}
	if err := writeAtomic(ed.backupFile(st), []byte(plan.cur)); err != nil {
		return fail("备份失败：" + err.Error())
	}
	if err := writeAtomic(ed.targetFile(st), []byte(plan.after)); err != nil {
		return fail("写入失败：" + err.Error())
	}
	ed.audit(st, "written", "owner", "")
	if st.Edit.Block != "" {
		return ed.applyNewService(ctx, st)
	}
	m, err := ed.Services()
	s := m[st.Edit.Service]
	if err != nil || s == nil {
		ed.restoreEdit(st)
		return fail("写入后的配置读不出该服务，已恢复原文件")
	}
	var res Result
	if s.Way == "docker" {
		res = ed.recreate(ctx, s)
	} else {
		res = ed.RestartKeep(ctx, s)
	}
	if res.Draining {
		st.Phase = "applying"
		ed.saveEdit(st)
		return true
	}
	ed.finishApply(ctx, st, res)
	return true
}

// recreate brings the compose project of docker service s up again (D-474);
// there is no drain, so the result is final.
func (ed *Editor) recreate(ctx context.Context, s *services.Service) Result {
	if err := ed.Docker.Recreate(ctx, s); err != nil {
		return Result{Service: s.Name, Status: "failed", Detail: err.Error()}
	}
	return Result{Service: s.Name, OK: true}
}

// backupFile is where the file st's edit replaces is kept.
func (ed *Editor) backupFile(st state) string {
	return filepath.Join(ed.editsDir(), "backups", st.ID+"-"+filepath.Base(ed.targetFile(st)))
}

func (ed *Editor) restoreEdit(st state) bool {
	b, err := os.ReadFile(ed.backupFile(st))
	return err == nil && writeAtomic(ed.targetFile(st), b) == nil
}

// finishApply judges the restart: settled means done; anything else restores
// the backup and restarts on it.
func (ed *Editor) finishApply(ctx context.Context, st state, res Result) {
	if res.OK {
		ed.endEdit(st, "applied", "applied", "owner", res.Detail,
			fmt.Sprintf("keeper：配置提议 %s 已应用：%s（提议人 %s，已重启并通过健康检查）", st.ID, editLabel(st.Edit), st.Edit.Proposer))
		return
	}
	why := res.Detail
	if why == "" {
		why = res.Status
	}
	if !ed.restoreEdit(st) {
		ed.endEdit(st, "failed: "+why, "failed", "owner", why, fmt.Sprintf("keeper：配置提议 %s 重启未通过（%s），且无法恢复备份，请立即检查 config/services.toml（备份在 keeper/configedits/backups）", st.ID, why))
		return
	}
	if m, err := ed.Services(); err == nil && m[st.Edit.Service] != nil {
		switch svc := m[st.Edit.Service]; {
		case svc.Way == "docker":
			if r := ed.recreate(ctx, svc); !r.OK {
				ed.notify("keeper：服务 %s 恢复旧配置后重新创建容器也失败（%s），请立即检查", svc.Name, r.Detail)
			}
		case ed.Restart != nil:
			ed.Restart(ctx, svc)
		}
	}
	ed.endEdit(st, "rolled-back", "rolled-back", "owner", why,
		fmt.Sprintf("keeper：配置提议 %s（%s）重启后没有通过健康检查（%s），已恢复原 services.toml 并重新启动服务", st.ID, editLabel(st.Edit), why))
}
