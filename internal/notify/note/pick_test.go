package note

import (
	"context"
	"errors"
	"testing"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

// asks is a lookup over fixed rows.
func asks(rows ...ask.Row) Lookup {
	return func(_ context.Context, id string) (ask.Row, error) {
		for _, r := range rows {
			if r.ID == id {
				return r, nil
			}
		}
		return ask.Row{}, ask.ErrUnknownAsk
	}
}

func row(id, status string) ask.Row { return ask.Row{Ask: ask.Ask{ID: id}, Status: status} }

// The ask a note is about: the explicit one, else the single open ask whose id
// is in the text (D-516).
// test:note-picks-its-ask (D-516)
func TestNotePicksItsAsk(t *testing.T) {
	ctx := context.Background()
	get := asks(row("Q-optdesk-120", "open"), row("Q-optdesk-121", "open"), row("Q-optdesk-99", "answered"), row("Q-pi-agent-lab-7", "open"))
	for _, c := range []struct {
		name, explicit, text, want string
	}{
		{"explicit", "Q-optdesk-121", "no id in here", "Q-optdesk-121"},
		{"explicit wins over the text", "Q-optdesk-121", "see Q-optdesk-120", "Q-optdesk-121"},
		{"id in the text", "", "[需审批] R-optdesk-293 超上限，Q-optdesk-120：resume 继续 / drop 放弃？", "Q-optdesk-120"},
		{"same id twice", "", "Q-optdesk-120 and again Q-optdesk-120.", "Q-optdesk-120"},
		{"project name with hyphens", "", "答 Q-pi-agent-lab-7,谢谢", "Q-pi-agent-lab-7"},
		{"two open asks", "", "Q-optdesk-120 或 Q-optdesk-121", ""},
		{"answered ask in the text", "", "Q-optdesk-99 已经答了", ""},
		{"open one next to an answered one", "", "Q-optdesk-99 和 Q-optdesk-120", "Q-optdesk-120"},
		{"id that does not exist", "", "Q-optdesk-555", ""},
		{"no id", "", "plain words, R-optdesk-120 is a requirement", ""},
	} {
		got, err := Pick(ctx, get, c.explicit, c.text)
		if err != nil || got.ID != c.want {
			t.Errorf("%s: picked %q, %v; want %q", c.name, got.ID, err, c.want)
		}
	}
	if _, err := Pick(ctx, get, "Q-optdesk-555", "x"); !errors.Is(err, ErrAskUnknown) {
		t.Errorf("explicit unknown ask: %v", err)
	}
	got, err := Pick(ctx, get, "Q-optdesk-99", "x")
	if !errors.Is(err, ErrAskClosed) || got.Status != "answered" {
		t.Errorf("explicit answered ask: %q, %v", got.Status, err)
	}
}
