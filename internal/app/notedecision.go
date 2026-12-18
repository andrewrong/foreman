package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/ops/window"
)

// MainWindow is how foremand reaches the main window while it runs: the mailbox
// its hooks drain into the session and the herdr wake (D-428). The stall code
// uses the same three calls to tell main about a stalled requirement (D-427).
type MainWindow struct {
	Running func(id string) (bool, error)
	Note    func(id, text string) error
	Wake    func(id string) error
}

// mainWindow is cfg's override or the real window package.
func (cfg Config) mainWindow() *MainWindow {
	if cfg.MainWindow != nil {
		return cfg.MainWindow
	}
	env := stallWindowEnv(cfg.Home, cfg.Logf)
	return &MainWindow{
		Running: func(id string) (bool, error) { return window.Running(env, id) },
		Note:    func(id, text string) error { return window.LeaveNote(env, id, text) },
		Wake:    func(id string) error { return window.Wake(env, id) },
	}
}

// decisionNote files a decision note and sends it to the owner with one tap
// button per option (D-528). With notify off nothing is saved: there is nobody
// to answer, so the main window must ask another way.
func (a *App) decisionNote(ctx context.Context, n *notifyRun, clk clock.Clock, from, question string, in []server.NoteOption) (string, error) {
	if n == nil {
		return "", fmt.Errorf("owner 通知未开启，无法发出决策请求，未保存")
	}
	opts := note.DefaultOptions()
	if len(in) > 0 {
		opts = opts[:0]
		for _, o := range in {
			opts = append(opts, ask.Option{ID: o.ID, Label: o.Label})
		}
	}
	st := note.Store{DB: a.Stores.Work, Clock: clk}
	id, err := st.AddDecision(ctx, from, question, opts)
	if err != nil {
		return "", err
	}
	nt := note.Note{ID: id, Text: strings.TrimSpace(question), Options: opts}
	notice := fmt.Sprintf("主窗口决策请求 #%d（来自 %s）：%s\n\n%s点下面的一个按钮回答；答案会直接回到主窗口", id, from, nt.Text, ask.ActionPrefix)
	if err := n.sendNote(ctx, notice, nt.Ask()); err != nil {
		return fmt.Sprintf("已留言 #%d，但发给 owner 失败，按钮未送出：%v", id, err), nil
	}
	return fmt.Sprintf("已发给 owner #%d，等待点按钮；答案会推给运行中的主窗口，也会出现在 foreman note list", id), nil
}

// tapFallback is the Answerer's fallback for ids the work store has no ask for:
// a decision note's buttons answer the note (D-528), anything else the keeper's book.
func (a *App) tapFallback(cfg Config, other func(context.Context, string, string) (ask.Result, error)) func(context.Context, string, string) (ask.Result, error) {
	return func(ctx context.Context, askID, option string) (ask.Result, error) {
		if _, ok := note.ParseAskID(askID); !ok {
			return other(ctx, askID, option)
		}
		st := note.Store{DB: a.Stores.Work, Clock: cfg.Clock}
		res, err := st.Tap(ctx, askID, option)
		if err != nil || res.Stale {
			return res, err
		}
		id, _ := note.ParseAskID(askID)
		q, _, _ := strings.Cut(res.Ask.What, "\n")
		if utf8.RuneCountInString(q) > 100 {
			q = string([]rune(q)[:100]) + "…"
		}
		text := fmt.Sprintf("note #%d answered: %s (%s). Question: %s", id, option, labelOf(res.Ask.Ask, option), q)
		if a.pushMain(cfg, text) {
			if err := st.Done(ctx, id); err != nil && cfg.Logf != nil {
				cfg.Logf("note %d answered but not marked done: %v", id, err)
			}
		}
		return res, nil
	}
}

// pushMain leaves text in the mailbox of a running main window and wakes it, and
// says whether main has it. A closed main window gets nothing: the note stays
// open with its answer, and main reads it at the next start. Failures only log.
func (a *App) pushMain(cfg Config, text string) bool {
	w := cfg.mainWindow()
	up, err := w.Running("main")
	if err != nil || !up {
		return false
	}
	if err := w.Note("main", text); err != nil {
		if cfg.Logf != nil {
			cfg.Logf("decision answer for main: %v", err)
		}
		return false
	}
	if err := w.Wake("main"); err != nil && cfg.Logf != nil {
		cfg.Logf("decision answer wake main: %v", err)
	}
	return true
}

func labelOf(a ask.Ask, option string) string {
	for _, o := range a.Options {
		if o.ID == option {
			return o.Label
		}
	}
	return option
}
