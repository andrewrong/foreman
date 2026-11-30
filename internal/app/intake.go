package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/role/intake"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// The intake conversation (D-098), wired: the owner's Telegram messages reach
// the scheduler through intakeBridge, an intake Run's reply goes back through
// intakeReplier, and the session itself is intakeStage.

// intakeStage is sched.SessionStage of the intake: the session machinery of
// sessionStage, but the context is the intake's and the output is draft.json
// and reply.md, judged by role/intake.
type intakeStage struct{ sessionStage }

func newIntakeStage(base sessionStage) intakeStage {
	base.prompt = ctxmd.IntakePrompt()
	base.contextOf = func(job sched.SessionJob) string { return ctxmd.RenderIntake(*job.Intake) }
	return intakeStage{base}
}

func (i intakeStage) Collect(_ context.Context, job sched.SessionJob, exited sched.Proc, timedOut bool) (model.Event, error) {
	env, err := i.env(job)
	if err != nil {
		return model.Event{}, err
	}
	exit, timedOut := exitOf(exited, timedOut)
	raw, ev := env.CollectRaw(i.request(job), exit, timedOut, intake.DraftFile)
	reply, _ := os.ReadFile(filepath.Join(job.RunDir, intake.ReplyFile)) // nil when the session wrote none
	return intake.Finish(raw, reply, ev, job.Intake.ReqID), nil
}

// intakeModel is sched.Deps.IntakeModel: the configured model of the role,
// Opus once the draft is size l (PI-3).
func intakeModel(cfg Config) func(model.Size) string {
	configured := cfg.Models["intake"]
	if configured == "" {
		configured = "sonnet" // skills.yaml: the default of the role
	}
	return func(size model.Size) string { return intake.ModelFor(configured, size) }
}

// intakeBridge is ask.Intake over the scheduler. A condition the owner caused
// is answered in text; anything else is an error for the log.
type intakeBridge struct{ s *sched.Scheduler }

// New handles "/new [project] [first message]". While the daemon serves one
// project, a first word that is not its name starts the requirement text
// instead: "/new calc 包加一个函数" opens a draft whose first turn is that
// sentence. With several projects (D-100) the project name is required, and a
// missing or unknown one is answered with the list of names.
func (b intakeBridge) New(ctx context.Context, arg string) (string, error) {
	arg = strings.TrimSpace(arg)
	first, rest, _ := strings.Cut(arg, " ")
	id, err := b.s.Drafts().IntakeNew(ctx, first)
	if len(b.s.Projects()) > 1 && (errors.Is(err, lifecycle.ErrUnknownProject) || errors.Is(err, lifecycle.ErrProjectRequired)) {
		return "请指定项目：/new <项目> [需求]。可用项目：" + strings.Join(b.s.Projects(), "、"), nil
	}
	if errors.Is(err, lifecycle.ErrUnknownProject) {
		rest = arg
		id, err = b.s.Drafts().IntakeNew(ctx, "")
	}
	if err != nil {
		return "", err
	}
	if rest = strings.TrimSpace(rest); rest != "" {
		if _, err := b.s.Drafts().IntakeMessage(ctx, rest); err != nil {
			return "", err
		}
		return "已开始草稿 " + id + "，正在看你的需求，稍后回复；/cancel 可丢弃。", nil
	}
	return "已开始草稿 " + id + "。说说你想做什么；/cancel 可丢弃。", nil
}

func (b intakeBridge) Cancel(ctx context.Context) (string, error) {
	id, err := b.s.Drafts().IntakeCancel(ctx)
	switch {
	case errors.Is(err, lifecycle.ErrNoDraft):
		return "There is no draft to cancel.", nil
	case err != nil:
		return "", err
	}
	return "Dropped draft " + id + ".", nil
}

func (b intakeBridge) Message(ctx context.Context, text string) (string, error) {
	_, err := b.s.Drafts().IntakeMessage(ctx, text)
	if errors.Is(err, lifecycle.ErrNoDraft) {
		return "There is no draft in progress. Send /new to start one.", nil
	}
	return "", err
}

func (b intakeBridge) Submit(ctx context.Context, runID string) (string, error) {
	problems, err := b.s.Drafts().IntakeSubmit(ctx, runID)
	switch {
	case errors.Is(err, lifecycle.ErrStale):
		return "Not submitted: the draft changed since this reply. Use the latest message.", nil
	case err != nil:
		return "", err
	case len(problems) > 0:
		return "Not submitted, the draft does not pass the checks:\n- " + strings.Join(problems, "\n- "), nil
	}
	return "Submitted.", nil
}

// intakeReplier is lifecycle.Replier over Telegram.
type intakeReplier struct {
	tg    *telegram.Notifier
	check privguard.Checker
}

func (r intakeReplier) Reply(ctx context.Context, rep lifecycle.IntakeReply) error {
	text, _, err := privguard.CheckText(r.check, rep.Text)
	if err != nil {
		return err
	}
	return r.tg.SendIntakeReply(ctx, text, rep.RunID)
}
