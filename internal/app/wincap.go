package app

import (
	"context"
	"log/slog"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/gemini"
	"github.com/andrewrong/foreman/internal/ops/wincap"
	"github.com/andrewrong/foreman/internal/ops/window"
)

// WindowCap builds the hook behind POST /v1/window-cap (D-426): a requirement
// window asks the daemon to run a capability with credentials the window's
// sandbox cannot reach. project reads the project's live configuration; gem is
// the Gemini CLI; every call, refused or not, is logged without its text.
func WindowCap(home string, clk clock.Clock, project func(name string) (schema.Project, bool), gem gemini.Consult, log *slog.Logger) func(ctx context.Context, window, capability, arg, input string) (string, error) {
	b := &wincap.Broker{
		Clock:   clk,
		Project: func(id string) (string, error) { return window.ProjectOf(home, id) },
		Policy: func(name, capability string) (wincap.Policy, bool) {
			p, ok := project(name)
			if !ok || capability != "gemini" {
				return wincap.Policy{}, ok
			}
			w := p.Window
			return wincap.Policy{Enabled: w.GeminiEnabled, MaxInputBytes: w.GeminiMaxPromptBytes, Timeout: w.GeminiTimeout.D(), PerHour: w.GeminiPerHour}, true
		},
		Caps: map[string]wincap.Run{
			"gemini": func(ctx context.Context, model, input string) (string, error) {
				return gem.Oneshot(ctx, gemini.Spec{Model: model, Prompt: input})
			},
		},
		Audit: func(r wincap.Record) {
			log.Info("window_capability", "window", r.Window, "project", r.Project, "capability", r.Capability,
				"input_bytes", r.InputBytes, "output_bytes", r.OutputBytes, "duration_ms", r.Duration.Milliseconds(), "outcome", r.Outcome)
		},
	}
	return func(ctx context.Context, window, capability, arg, input string) (string, error) {
		return b.Call(ctx, wincap.Request{Window: window, Capability: capability, Arg: arg, Input: input})
	}
}
