package configedit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// newServiceQuestion is the owner's question for a proposed new service
// (D-467): the full block, verbatim, is what the owner approves.
func newServiceQuestion(id string, e services.Edit) ask.Ask {
	why := strings.TrimSpace(e.Reason)
	if len([]rune(why)) > 100 { // the block must fit in the message whole
		why = string([]rune(why)[:100]) + "…"
	}
	block := strings.TrimSpace(e.Block)
	return ask.Ask{
		ID: "keeper-config-" + id, HItem: "keeper", Subject: e.Service, Category: "B",
		Title:       fmt.Sprintf("要在 services.toml 里新增服务 %s 吗？", e.Service),
		Situation:   fmt.Sprintf("提议人 %s 想把下面这一段原样追加到 config/services.toml 末尾，新增服务 %s。理由：%s\n\n%s", e.Proposer, e.Service, why, block),
		What:        "把提议的服务段原样追加到 config/services.toml 末尾（全文见现状）",
		Changes:     "选应用：keeper 先备份 services.toml，把上面这一段原样追加到末尾，重新读取确认服务已声明；不重启任何服务，也不部署新服务（首次部署由你用 foreman deploy " + e.Service + " 决定）。选拒绝：什么都不改，并告知提议人",
		Checked:     "段内只有 [services." + e.Service + "] 与可选的 env 段；名字未被占用；用 keeper 自己的解码与校验（含每种 way）通过；追加后解码结果等于原配置加这一项；env 名与值不像密钥",
		Recommended: "reject",
		Options: []ask.Option{
			{ID: "apply", Label: "追加服务", Effect: "把上面的服务段原样追加到 services.toml，不重启、不部署"},
			{ID: "reject", Label: "拒绝", Effect: "不改任何东西，告知提议人"},
		},
	}
}

// applyNewService finishes an approved new-service proposal after the file was
// written: the keeper must now see the service; nothing is restarted or
// deployed (the first deploy is the owner's, D-467).
func (ed *Editor) applyNewService(ctx context.Context, st state) bool {
	m, err := ed.Services()
	if err != nil || m[st.Edit.Service] == nil {
		ed.restoreEdit(st)
		ed.endEdit(st, "failed: 写入后的配置读不出该服务，已恢复原文件", "failed", "owner", "reload", fmt.Sprintf("keeper：配置提议 %s（%s）没有应用：写入后的配置读不出该服务，已恢复原文件", st.ID, editLabel(st.Edit)))
		return false
	}
	ed.endEdit(st, "applied", "applied", "owner", "", fmt.Sprintf("keeper：配置提议 %s 已应用：%s（提议人 %s）。尚未部署，首次部署请执行 foreman deploy %s", st.ID, editLabel(st.Edit), st.Edit.Proposer, st.Edit.Service))
	return true
}

// CheckShown refuses a new-service proposal whose block would not appear whole
// in the owner's message: the owner approves what the message shows (D-467).
func CheckShown(id string, e services.Edit) error {
	if e.Block == "" {
		return nil
	}
	if !strings.Contains(Question(id, e).Text(), strings.TrimSpace(e.Block)) {
		return fmt.Errorf("服务段太长（%d 字符），审批消息放不下全文；请精简后再提议", len([]rune(e.Block)))
	}
	return nil
}

// Propose judges a new-service proposal against the live services file of home
// exactly as the keeper will (validate, append, re-decode, then judge, the
// last being the caller's loader with the projects) and returns the id the
// caller queues it under. Nothing is written (D-467).
func Propose(home string, e services.Edit, judge func(after []byte) error) (string, error) {
	if e.Block == "" {
		return "", fmt.Errorf("没有服务段")
	}
	if err := e.Validate(); err != nil {
		return "", err
	}
	cur, err := os.ReadFile(filepath.Join(home, "config", "services.toml"))
	if err != nil {
		return "", err
	}
	after, err := services.ApplyEdit(string(cur), e)
	if err == nil {
		err = services.CheckEdit(home, string(cur), after, e)
	}
	if err == nil && judge != nil {
		err = judge([]byte(after))
	}
	if err != nil {
		return "", err
	}
	id, err := NewID()
	if err != nil {
		return "", err
	}
	return id, CheckShown(id, e)
}

// NewID is a fresh proposal id.
func NewID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "ce-" + hex.EncodeToString(b[:]), nil
}
