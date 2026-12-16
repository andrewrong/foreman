package configedit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// TTL is how long a config proposal waits for the owner's tap; after that
// nothing changes and the proposer is told (D-377).
const TTL = 24 * time.Hour

// Owner is the owner's channel: questions and their answers.
type Owner interface {
	Ask(ctx context.Context, a ask.Ask) error
	Answer(ctx context.Context, id string) (string, error)
}

// Result is how a restart ended. The keeper's deployer reports it; Draining
// means the restart waits for the service to drain and its result arrives
// later through Process.
type Result struct {
	Service  string
	Status   string
	OK       bool
	Draining bool
	Detail   string
}

// Editor runs config proposals (D-377): it validates them, asks the owner,
// and on a yes backs up, writes, restarts and judges the service. The keeper
// owns one and hands in what it touches through these fields.
type Editor struct {
	Home  string
	Clock clock.Clock
	Owner Owner
	// Notify tells the owner something (plain text).
	Notify func(format string, a ...any)
	// Services is the declared services as services.toml says now.
	Services func() (map[string]*services.Service, error)
	// CheckServices judges a candidate services.toml (nil: not judged).
	CheckServices func(ctx context.Context, candidate []byte) error
	// RestartKeep restarts s on its current release and stops it when it does
	// not settle; Restart does the normal restart (with its own rollback).
	RestartKeep func(ctx context.Context, s *services.Service) Result
	Restart     func(ctx context.Context, s *services.Service)
	// Docker brings a way = "docker" service's compose project up again with
	// the declaration as it is now (D-474); nil: docker services take no edit.
	Docker interface {
		Recreate(ctx context.Context, s *services.Service) error
	}
}

func (ed *Editor) notify(format string, a ...any) {
	if ed.Notify != nil {
		ed.Notify(format, a...)
	}
}

// state is one proposal on disk (keeper/configedits/<id>.json): the
// proposer reads the outcome from it (`foreman config proposal <id>`).
type state struct {
	ID      string        `json:"id"`
	Edit    services.Edit `json:"edit"`
	Ask     ask.Ask       `json:"ask"`
	Sent    bool          `json:"sent"`
	Phase   string        `json:"phase"`            // asking, applying, done
	Target  string        `json:"target,omitempty"` // env file the edit wrote ("": services.toml)
	Outcome string        `json:"outcome,omitempty"`
	At      time.Time     `json:"at"`
}

// Audit is one line of keeper/config-edits.jsonl: who proposed, who
// approved, what happened (D-377).
type Audit struct {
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

func (ed *Editor) editsDir() string { return filepath.Join(ed.Home, "keeper", "configedits") }
func (ed *Editor) servicesFile() string {
	return filepath.Join(ed.Home, "config", "services.toml")
}

func (ed *Editor) saveEdit(st state) {
	_ = os.MkdirAll(ed.editsDir(), 0o700)
	raw, _ := json.Marshal(st)
	_ = writeAtomic(filepath.Join(ed.editsDir(), st.ID+".json"), raw)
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

func (ed *Editor) audit(st state, step, approver, detail string) {
	a := Audit{Time: ed.Clock.Now(), ID: st.ID, Step: step, Service: st.Edit.Service, Key: st.Edit.Key,
		Value: st.Edit.Value, Proposer: st.Edit.Proposer, Approver: approver, Detail: detail}
	if st.Edit.Block != "" {
		a.Key, a.Value = "new-service", st.Edit.Block
	}
	if st.Edit.Move != "" {
		a.Key = "env-" + st.Edit.Move // never the values
	}
	raw, _ := json.Marshal(a)
	_ = os.MkdirAll(filepath.Join(ed.Home, "keeper"), 0o700)
	if f, err := os.OpenFile(filepath.Join(ed.Home, "keeper", "config-edits.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		_, _ = f.Write(append(raw, '\n'))
		f.Close()
	}
}

// Outcome is the phase (asking, applying, done) and outcome (applied,
// rolled-back, rejected, expired, "invalid: why", ...) of proposal id; ok is
// false when the keeper has not seen it.
func Outcome(home, id string) (phase, outcome string, ok bool) {
	raw, err := os.ReadFile(filepath.Join(home, "keeper", "configedits", id+".json"))
	if err != nil {
		return "", "", false
	}
	var st state
	if json.Unmarshal(raw, &st) != nil {
		return "", "", false
	}
	return st.Phase, st.Outcome, true
}

func (ed *Editor) endEdit(st state, outcome, step, approver, detail, notice string) {
	st.Phase, st.Outcome = "done", outcome
	ed.saveEdit(st)
	ed.audit(st, step, approver, detail)
	if notice != "" {
		ed.notify("%s", notice)
	}
}

func editLabel(e services.Edit) string {
	if e.Block != "" {
		return "新增服务 " + e.Service
	}
	if e.Move != "" {
		what, _ := moveWords(e.Move)
		return fmt.Sprintf("%s 的环境变量%s", e.Service, what)
	}
	return fmt.Sprintf("%s 的 %s = %s", e.Service, e.Key, e.Value)
}

// Open validates a proposal and, if it holds, asks the owner. Nothing in
// the declaration changes here.
func (ed *Editor) Open(ctx context.Context, id string, e services.Edit, m map[string]*services.Service) {
	st := state{ID: id, Edit: e, Phase: "asking", At: ed.Clock.Now()}
	ed.audit(st, "proposed", "", e.Reason)
	invalid := func(why string) {
		ed.endEdit(st, "invalid: "+why, "invalid", "", why, fmt.Sprintf("keeper：配置提议 %s（%s，提议人 %s）被拒绝：%s", id, editLabel(e), e.Proposer, why))
	}
	if id == "" || strings.ContainsAny(id, "/|\n") {
		invalid("提议没有合法的 id")
		return
	}
	if err := e.Validate(); err != nil {
		invalid(err.Error())
		return
	}
	s := m[e.Service]
	switch {
	case e.Block != "":
		if s != nil {
			invalid("服务 " + e.Service + " 已经声明")
			return
		}
	case s == nil:
		invalid("没有声明的服务 " + e.Service)
		return
	case s.IsInstall():
		invalid("服务 " + e.Service + " 是安装型服务，不接受配置提议")
		return
	case s.Way == "docker" && ed.Docker == nil:
		invalid("服务 " + e.Service + " 由 docker compose 管理，keeper 没有接入 docker，不接受配置提议")
		return
	case s.Way == "docker" && e.Move == "" && !strings.HasPrefix(e.Key, "env."):
		invalid("服务 " + e.Service + " 由 docker compose 管理，只接受 env.X 提议与环境变量搬移")
		return
	}
	if e.Move != "" {
		ed.openMove(st, invalid)
		return
	}
	plan, err := ed.planEdit(ctx, e)
	if err == nil && plan.after == plan.cur {
		err = errors.New("提议的值与现状相同")
	}
	if err != nil {
		invalid(err.Error())
		return
	}
	st.Ask = Question(st.ID, e)
	if err := CheckShown(st.ID, e); err != nil {
		invalid(err.Error())
		return
	}
	if err := st.Ask.Validate(); err != nil {
		invalid("询问无效：" + err.Error())
		return
	}
	ed.saveEdit(st)
}

// Question is the owner's question for a proposal: category B, apply or reject,
// reject recommended (every change needs the owner's tap, D-377).
func Question(id string, e services.Edit) ask.Ask {
	if e.Block != "" {
		return newServiceQuestion(id, e)
	}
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
