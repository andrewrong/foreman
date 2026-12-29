package app

import (
	"context"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
)

// Admission standard wiring (D-323, D-324): the note for the development
// window.

// notifyMain leaves text as a note for the development window (D-414): admission
// items that need configuration, credentials or repository settings are not the
// owner's to settle, so nothing goes to Telegram. Unlike a push it works before
// notification is wired, as Compose runs the first check.
func (a *App) notifyMain(clk clock.Clock) func(context.Context, string) {
	return func(ctx context.Context, text string) {
		_ = a.addMainNote(ctx, clk, text)
	}
}

// addMainNote stores text as a note from foreman, cut to the note limit.
func (a *App) addMainNote(ctx context.Context, clk clock.Clock, text string) error {
	if len(text) > note.MaxText {
		text = strings.ToValidUTF8(text[:note.MaxText], "")
	}
	_, err := note.Store{DB: a.Stores.Work, Clock: clk}.Add(ctx, "foreman", text)
	return err
}
