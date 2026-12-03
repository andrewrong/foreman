package ask

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Deliver hands an owner answer to the state machine. The daemon wires it to
// Engine.TransitionReq with an owner_answer event; the option id is the
// event's answer (state-machine.yaml table B, H14..H23).
type Deliver func(ctx context.Context, reqID, askID, option string) error

// Answerer turns a tap into one owner_answer.
type Answerer struct {
	Store   Store
	Deliver Deliver
	// Fallback handles taps on ids the store does not know: the asks of other
	// parts of foreman that keep their own record (the keeper's, D-136).
	Fallback func(ctx context.Context, askID, option string) (Result, error)
}

// Result is what a tap led to.
type Result struct {
	Ask Row
	// Option is the chosen option id when the tap was applied.
	Option string
	// Stale is true when the ask was no longer open (answered by an earlier
	// tap, moot, or expired): nothing was delivered.
	Stale bool
}

// Summary is the line that replaces the buttons (owner-facing, so Chinese).
// A tap on an older copy of an ask that was already answered gets a clear
// no-op reply naming what was chosen (D-265).
func (r Result) Summary() string {
	if r.Stale {
		if r.Ask.Answer != "" {
			return fmt.Sprintf("该询问已处理：%s（%s），本次点击无效", r.Ask.label(r.Ask.Answer), statusZh(r.Ask.Status))
		}
		return fmt.Sprintf("该询问已处理（%s），本次点击无效", statusZh(r.Ask.Status))
	}
	return "已回答：" + r.Ask.label(r.Option)
}

func statusZh(status string) string {
	switch status {
	case "answered":
		return "已回答"
	case "moot":
		return "已失效"
	case "expired":
		return "已过期"
	}
	return status
}

// Answer applies option to ask askID. A tap on an ask that is no longer open
// is not an error: it is reported as stale so the message can be closed.
func (a Answerer) Answer(ctx context.Context, askID, option string) (Result, error) {
	row, err := a.Store.Get(ctx, askID)
	if errors.Is(err, ErrUnknownAsk) && a.Fallback != nil {
		return a.Fallback(ctx, askID, option)
	}
	if err != nil {
		return Result{}, err
	}
	if row.Status != "open" {
		return Result{Ask: row, Stale: true}, nil
	}
	if !slices.ContainsFunc(row.Options, func(o Option) bool { return o.ID == option }) {
		return Result{}, fmt.Errorf("ask %s: %q is not one of its options", askID, option)
	}
	if err := a.Deliver(ctx, row.ReqID, askID, option); err != nil {
		// A concurrent tap may have answered it between the read and the
		// transition; then this one is stale, not failed.
		if now, gerr := a.Store.Get(ctx, askID); gerr == nil && now.Status != "open" {
			return Result{Ask: now, Stale: true}, nil
		}
		return Result{}, fmt.Errorf("ask %s: %w", askID, err)
	}
	return Result{Ask: row, Option: option}, nil
}
