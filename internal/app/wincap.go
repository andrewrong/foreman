package app

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/ops/wincap"
	"github.com/andrewrong/foreman/internal/ops/window"
)

// agyPerDay is how many consults one project's windows get a day (D-711).
const agyPerDay = 100

// WindowCap builds the hook behind POST /v1/window-cap (D-426): a requirement
// window asks the daemon to run a capability with credentials the window's
// sandbox cannot reach. project reads the project's live configuration; rt says
// where the Agy CLI and its login are. What a window sends is checked first and
// the CLI runs in a sandbox of its own (D-711); every call, refused or not, is
// logged without its text.
func WindowCap(cfg Config, rt schema.RuntimeWindow, project func(name string) (schema.Project, bool), log *slog.Logger) func(ctx context.Context, window, capability, arg, input string) (string, error) {
	gem := agy.Consult{Command: rt.AgyCommand, Home: rt.AgyHome, Box: agyBox{cfg}, Tag: agy.Tag(cfg.Home)}
	if err := agy.Sweep(gem.Tag); err != nil { // calls a killed daemon left
		log.Warn("agy leftovers not removed", "err", err)
	}
	b := &wincap.Broker{
		Clock:   cfg.Clock,
		Project: func(id string) (string, error) { return window.ProjectOf(cfg.Home, id) },
		Policy: func(name, capability string) (wincap.Policy, bool) {
			p, ok := project(name)
			if !ok || capability != "agy" {
				return wincap.Policy{}, ok
			}
			w := p.Window
			return wincap.Policy{Enabled: w.AgyEnabled, MaxInputBytes: w.AgyMaxPromptBytes, Timeout: w.AgyTimeout.D(), PerHour: w.AgyPerHour, PerDay: agyPerDay}, true
		},
		Caps: map[string]wincap.Run{
			"agy": func(ctx context.Context, model, input string) (string, error) {
				return gem.Oneshot(ctx, agy.Spec{Model: model, Prompt: input})
			},
		},
		Local: map[string]wincap.Local{keepercmd.ProposeCapability: keepercmd.WindowPropose(cfg.Home)},
		Check: func(name, _, text string) error { return checkPrompt(cfg, name, text) },
		Usage: filepath.Join(cfg.Home, "run", "window-cap.json"),
		Audit: func(r wincap.Record) {
			log.Info("window_capability", "window", r.Window, "project", r.Project, "capability", r.Capability,
				"input_bytes", r.InputBytes, "output_bytes", r.OutputBytes, "duration_ms", r.Duration.Milliseconds(), "outcome", r.Outcome)
		},
	}
	return func(ctx context.Context, window, capability, arg, input string) (string, error) {
		return b.Call(ctx, wincap.Request{Window: window, Capability: capability, Arg: arg, Input: input})
	}
}
