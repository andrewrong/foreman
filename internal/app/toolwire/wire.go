package toolwire

import (
	"context"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Deps are what the daemon gives the tool version work (D-559): the stores,
// mise, and the note channel. Nothing here files requirements or asks the owner.
type Deps struct {
	Clock  clock.Clock
	Global *sqlite.DB
	Home   string // the watch state lives under it

	Mise        toolmise.Mise
	Hook        toolmise.Hook
	PostInstall []string // tools.post_install
	Note        func(ctx context.Context, text string) error
	Logf        func(format string, args ...any)
}

// Assemble builds the daemon's tool version work: a Runner of the release watch
// (which only records an available version, D-559) and the Views for
// `foreman tools` and `foreman status`.
func Assemble(d Deps) (*Runner, *Views) {
	store := toolver.NewStore(d.Global, d.Clock)
	watch := toolmise.New(toolmise.Config{Clock: d.Clock, Mise: d.Mise, Table: store, Hook: d.Hook,
		StatePath: filepath.Join(d.Home, "tools-watch.json"), PostInstall: d.PostInstall, Note: d.Note})
	runner := NewRunner(d.Clock, []Step{
		{Name: "发布检测", Run: watch.Tick},
	})
	return runner, &Views{Store: store, Watch: watch, Runner: runner, Clock: d.Clock, Logf: d.Logf}
}
