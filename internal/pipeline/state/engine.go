package state

import (
	"log/slog"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
)

// Config and Deadlines live in package decide (a pure leaf).
type (
	Config    = decide.Config
	Deadlines = decide.Deadlines
)

// Engine holds the clock, the config and the logger of the creation and
// owner-notice writers; build one with NewEngine (injected clock, C-05).
type Engine struct {
	clk clock.Clock
	cfg Config
	log *slog.Logger // D-186; nil logs nothing
}

// NewEngine returns an Engine. A nil clk means the real clock.
func NewEngine(clk clock.Clock, cfg Config) *Engine {
	if clk == nil {
		clk = clock.Real()
	}
	return &Engine{clk: clk, cfg: cfg.WithDefaults()}
}
