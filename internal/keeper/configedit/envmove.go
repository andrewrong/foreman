package configedit

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// moveWords is how the owner's text names the two directions (D-461).
func moveWords(move string) (what, where string) {
	if move == services.MoveJoin {
		return "搬回", "services.toml 的 [services.<服务>.env] 段"
	}
	return "搬出", "独立的环境文件 config/env/<服务>.env（services.toml 里改为 env_file）"
}

// moveQuestion is the owner's question for an env move. It shows the service,
// the number of variables and their names, and that the resolved environment is
// the same; it never shows a value.
func moveQuestion(id string, e services.Edit, p services.EnvMove) ask.Ask {
	what, where := moveWords(e.Move)
	where = strings.ReplaceAll(where, "<服务>", e.Service)
	names := strings.Join(p.Keys, "、")
	return ask.Ask{
		ID: "keeper-config-" + id, HItem: "keeper", Subject: e.Service, Category: "B",
		Title:       fmt.Sprintf("要把服务 %s 的环境变量%s吗？", e.Service, what),
		Situation:   fmt.Sprintf("提议人 %s 想把服务 %s 的 %d 个环境变量原样%s到 %s。变量名：%s。全部一致：搬移前后变量名与每个值逐字节相同。理由：%s", e.Proposer, e.Service, len(p.Keys), what, where, names, strings.TrimSpace(e.Reason)),
		What:        fmt.Sprintf("把服务 %s 的环境变量%s（只换存放位置，变量与值不变）", e.Service, what),
		Changes:     "选应用：keeper 先备份 services.toml，写入新位置（文件权限 0600），再读回配置确认所有服务得到的环境逐字节相同；不重启任何服务。不一致则恢复原文件并告诉你。选拒绝：什么都不改。界面不显示任何值",
		Checked:     fmt.Sprintf("全部一致：该服务 %d 个变量，变量名集合与每个值逐字节相同；其他服务与该服务的其他配置不变；配置语法与 foreman config check 通过", len(p.Keys)),
		Recommended: "reject",
		Options: []ask.Option{
			{ID: "apply", Label: "搬移，不重启", Effect: "改写 services.toml 并写环境文件，环境不变，不重启"},
			{ID: "reject", Label: "拒绝", Effect: "不改任何东西，告知提议人"},
		},
	}
}

// ProposeMove plans an env move against the live services file of home as the
// keeper will and returns the id the caller queues it under; nothing is written
// (D-461).
func ProposeMove(home string, e services.Edit) (string, error) {
	if e.Move == "" {
		return "", fmt.Errorf("没有搬移方向")
	}
	if err := e.Validate(); err != nil {
		return "", err
	}
	cur, err := os.ReadFile(filepath.Join(home, "config", "services.toml"))
	if err != nil {
		return "", err
	}
	if _, err := services.PlanEnvMove(home, string(cur), e.Move, e.Service, os.ReadFile); err != nil {
		return "", err
	}
	return newID()
}

func (ed *Editor) openMove(st state, invalid func(string)) {
	cur, err := os.ReadFile(ed.servicesFile())
	if err != nil {
		invalid(err.Error())
		return
	}
	p, err := services.PlanEnvMove(ed.Home, string(cur), st.Edit.Move, st.Edit.Service, os.ReadFile)
	if err != nil {
		invalid(err.Error())
		return
	}
	st.Ask = moveQuestion(st.ID, st.Edit, p)
	if err := st.Ask.Validate(); err != nil {
		invalid("询问无效：" + err.Error())
		return
	}
	ed.saveEdit(st)
}

// applyMove is the owner's yes for an env move: plan again on the file as it is
// now, write the env file, back up and write services.toml, read the config back
// and require every service's Env to be what it was. Nothing is restarted: the
// environment a process gets does not change (D-461).
func (ed *Editor) applyMove(ctx context.Context, st state, fail func(string) bool) bool {
	e := st.Edit
	cur, err := os.ReadFile(ed.servicesFile())
	if err != nil {
		return fail(err.Error())
	}
	before, err := ed.Services()
	if err != nil {
		return fail(err.Error())
	}
	p, err := services.PlanEnvMove(ed.Home, string(cur), e.Move, e.Service, os.ReadFile)
	if err != nil {
		return fail("文件在提议之后变了，不再适用：" + err.Error())
	}
	envPath := services.EnvFilePath(ed.Home, p.File)
	split := e.Move == services.MoveSplit
	if split {
		if err := os.MkdirAll(filepath.Dir(envPath), 0o700); err != nil {
			return fail(err.Error())
		}
		if err := writeAtomic(envPath, []byte(p.FileText)); err != nil {
			return fail("写入环境文件失败：" + err.Error())
		}
	}
	undo := func(why string) bool {
		if split {
			_ = os.Remove(envPath)
		}
		return fail(why)
	}
	if ed.CheckServices != nil {
		if err := ed.CheckServices(ctx, []byte(p.Toml)); err != nil {
			return undo(err.Error())
		}
	}
	bdir := filepath.Join(ed.editsDir(), "backups")
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		return undo(err.Error())
	}
	if err := writeAtomic(filepath.Join(bdir, st.ID+"-services.toml"), cur); err != nil {
		return undo("备份失败：" + err.Error())
	}
	if err := writeAtomic(ed.servicesFile(), []byte(p.Toml)); err != nil {
		return undo("写入失败：" + err.Error())
	}
	ed.audit(st, "written", "owner", "")
	after, err := ed.Services()
	if err != nil || !maps.EqualFunc(before, after, func(a, b *services.Service) bool { return maps.Equal(a.Env, b.Env) }) {
		ed.restoreEdit(st)
		return undo("写入后读回的环境与原来不一致，已恢复原文件")
	}
	if !split { // the file's content now lives in services.toml; keep the file in the backups
		if err := os.Rename(envPath, filepath.Join(bdir, st.ID+"-"+e.Service+".env")); err != nil {
			ed.restoreEdit(st)
			return fail("无法收起环境文件，已恢复原文件：" + err.Error())
		}
	}
	ed.endEdit(st, "applied", "applied", "owner", "", fmt.Sprintf("keeper：配置提议 %s 已应用：%s（提议人 %s）。%d 个变量全部一致，服务未重启", st.ID, editLabel(e), e.Proposer, len(p.Keys)))
	return true
}
