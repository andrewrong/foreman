package failure

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// kindPreflight is the notify_queue kind of the owner's one-line preflight FYI.
const kindPreflight = "outcome_preflight"

// preflightFrom is the from_window of the main-window note.
const preflightFrom = "foreman"

// Preflight reports a failing project preflight (D-384): one note for the main
// window, which fixes foreman, and one owner FYI that says nothing is asked of
// him. work is the project's work.db, where main_notes and notify_queue live.
type Preflight struct {
	Work    *sqlite.DB
	Clock   clock.Clock
	Project string
}

// Report writes the note and the FYI for an environment failure record.
func (p Preflight) Report(ctx context.Context, rec HealthRecord) error {
	why := strings.Join(rec.Command, " ")
	if why == "" {
		why = "（无命令信息）"
	}
	if rec.cut() {
		why += "（" + rec.cause() + "）"
	}
	reason := rec.cause()
	if rec.EnvSig != "" {
		reason = strings.TrimSpace(reason + " " + rec.EnvSig)
	}
	head := fmt.Sprintf("foreman 项目 %s 开工前自检未通过，环境有问题，需要主窗口修复（owner 只收到通知，无需操作）\n命令：%s\n原因：%s\n提交：%s\n"+
		"该项目已暂停派发新的 code 会话；修好并发布新版本后，下次启动自检通过会自动恢复；处理完请 foreman note done 本条。\n日志末尾：\n",
		p.Project, why, reason, short7(rec.Head))
	tail := state.Redact(rec.LogTail)
	if room := note.MaxText - len(head); len(tail) > room {
		tail = strings.ToValidUTF8(tail[len(tail)-max(room, 0):], "")
	}
	text := strings.TrimSpace(head + tail)
	if !utf8.ValidString(text) || len(text) > note.MaxText {
		text = strings.ToValidUTF8(text[:note.MaxText], "")
	}
	if _, err := (note.Store{DB: p.Work, Clock: p.Clock}).Add(ctx, preflightFrom, text); err != nil {
		return err
	}
	now := p.Clock.Now().UTC().Format("2006-01-02T15:04:05Z")
	msg := fmt.Sprintf("项目 %s 开工前自检未通过（%s）：%s；该项目暂停派发新的 code 会话，已转给主窗口修复\n你要做的：无需操作（主窗口修复 foreman 后，下次启动自检通过会自动恢复派发）",
		p.Project, short7(rec.Head), why)
	return queueNotice(ctx, p.Work, "preflight/"+p.Project+"@"+now, msg, now)
}

// queueNotice queues one message of the environment's self checks to the owner.
func queueNotice(ctx context.Context, work *sqlite.DB, subject, msg, now string) error {
	return work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES (?, NULL, ?, ?, ?)`,
			kindPreflight, subject, msg, now)
		return err
	})
}

func short7(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// PreflightLines is the `foreman status` preflight line of the project, for
// every project: not yet done, passed, or failed (D-384).
func (h *Health) PreflightLines() (out []string) {
	rec := h.Last()
	if h.Enabled && rec != nil && rec.Uncapped != "" {
		defer func() { // D-735
			out = append(out, fmt.Sprintf("项目 %s：本机 node 测试没有限并行，因为命令经由脚本（%s）", h.Project, rec.Uncapped))
		}()
	}
	switch {
	case !h.Enabled:
		return nil
	case rec == nil:
		return []string{fmt.Sprintf("项目 %s 开工前自检：尚未进行", h.Project)}
	case rec.OK:
		return []string{fmt.Sprintf("项目 %s 开工前自检：通过（%s，%s）", h.Project, short7(rec.Head), rec.At)}
	case !rec.Env:
		if cmd, code, ok := killedCommand(rec.LogTail); ok {
			return []string{fmt.Sprintf("项目 %s 开工前自检：命令 %s 被系统杀掉（exit %s，多半是内存不足或超时），不是项目自己的测试失败（%s）", h.Project, cmd, code, short7(rec.Head))}
		}
		line := fmt.Sprintf("项目 %s 开工前自检：环境可用，项目自己的测试未通过（%s）", h.Project, short7(rec.Head))
		if len(rec.Failing) > 0 {
			line += "；不暂停派发，也不自动开修复需求：" + failingTests(rec.Failing)
		}
		return []string{line}
	}
	out = h.Lines()
	out[0] = strings.Replace(out[0], "体检未通过", "开工前自检：未通过", 1)
	return out
}

// killedCommand reads the "command: <argv> (exit N)" head of a failure log and
// reports the command when N says a signal ended it: 137 and 143 are 128+9 and
// 128+15, 247 is 128+119 as some runners report it, -9 is the raw signal. This
// only words the display; whether the failure counts as environment is decided
// elsewhere and not changed (D-546).
func killedCommand(logTail string) (cmd, code string, ok bool) {
	head, _, _ := strings.Cut(logTail, "\n")
	m := killedHead.FindStringSubmatch(head)
	if m == nil {
		return "", "", false
	}
	switch m[2] {
	case "137", "143", "247", "-9":
		return m[1], m[2], true
	}
	return "", "", false
}

var killedHead = regexp.MustCompile(`^command: (.+) \(exit (-?\d+)\)$`)
