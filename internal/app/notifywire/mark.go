package notifywire

import (
	"context"
	"errors"

	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// ownerKey marks a context as the owner's own channel.
type ownerKey struct{}

// OwnerTap makes deliver the owner's own when chat is his private one, whose id
// is positive: anyone in a group can press a button. It is the only channel that
// can let a marked line through, since any process of this user can post to the
// daemon's socket or the web console, and unset the FOREMAN_CALLER that names a
// window (D-709).
func OwnerTap(chat int64, deliver ask.Deliver) ask.Deliver {
	if chat <= 0 {
		return deliver
	}
	return func(ctx context.Context, reqID, askID, option string) error {
		return deliver(context.WithValue(ctx, ownerKey{}, true), reqID, askID, option)
	}
}

// Marks settles the answers to an allow-mark question with the approvals of
// the privacy gate (D-709, D-720).
type Marks struct {
	Store *leaks.MarkStore
	Life  *bpapply.Blueprint
}

// Settle records what the owner lets through before the requirement moves on;
// only his Telegram tap may say so.
func (m Marks) Settle(ctx context.Context, reqID, askID, option string) error {
	switch option {
	case bpapply.OptionMarkReal: // only stricter; it takes back what a failed "fake" left
		return m.Store.Revoke(ctx, reqID)
	case bpapply.OptionMarkOK:
	default:
		return nil
	}
	if ctx.Value(ownerKey{}) == nil {
		return errors.New("放行只认 owner 在 Telegram 里点的按钮，请在 Telegram 回答（命令行、web 控制台和窗口的回答不算）")
	}
	err := m.Store.Approve(ctx, reqID, askID)
	if !errors.Is(err, leaks.ErrOldQuestion) {
		return err
	}
	if err := m.Life.AskMarkAgain(ctx, reqID, askID); err != nil {
		return err
	}
	return ask.Said{Text: "没有放行：这条询问是旧版本发的，可能没有列全要放行的内容。foreman 正在重新检查，会再发一条列全的询问，请在那一条上回答"}
}

// Undo is "it is real" on a question already answered with "it is fake". Like
// that answer on an open question it counts from every channel: it only makes
// things stricter.
func (m Marks) Undo(ctx context.Context, reqID, askID, _ string) error {
	got, err := m.Life.RevokeMark(ctx, reqID, askID, func() error { return m.Store.Withdraw(ctx, askID) })
	const replace = "请更换这个密钥"
	switch {
	case errors.Is(err, leaks.ErrNotRecorded):
		return ask.Said{Over: true, Text: "没有撤销：旧版本没有记下这次放行了哪些内容，没有做任何改动。需要的话取消该需求；内容如果是真的，" + replace}
	case err != nil:
		return err
	case got.Refused == bpapply.MarkMerged:
		return ask.Said{Over: true, Text: "来不及撤销：内容已经合并进主分支，没有做任何改动。" + replace}
	case got.Refused == bpapply.MarkMerging:
		return ask.Said{Text: "暂时不能撤销：合并请求刚发出，还没有结果，没有做任何改动。请过几分钟再点一次；如果那时已合并，" + replace}
	}
	text := "已撤销放行"
	if got.Pushed {
		text += "并停止合并。但这些内容已经推送到 GitHub 上的需求分支，" + replace + "，也不要手动合并它的 PR"
	}
	switch got.State {
	case blueprint.Dropped:
		text += "。该需求已取消，没有别的要做"
	case blueprint.HandedOff:
		text += "。该需求在人工接手状态：重试时 coder 会先删掉它们"
	default:
		text += "。需求已退回，由 coder 删掉它们"
		if got.Pushed {
			text += "；foreman 不改写已推送的提交，删不干净时会转人工处理"
		}
	}
	return ask.Said{Text: text}
}
