package toolwire

import (
	"context"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Deps are what the daemon gives the tool version work (D-537): the stores, and
// the parts that touch the outside (mise, the mirrors, the draft inbox, the
// notes, Telegram).
type Deps struct {
	Clock  clock.Clock
	Global *sqlite.DB
	Work   *sqlite.DB
	Home   string // the ask book and the watch state live under it

	Mise        toolmise.Mise
	Hook        toolmise.Hook
	PostInstall []string // tools.post_install

	Projects func() []string
	ReadMise func(ctx context.Context, project string) ([]byte, bool, error)
	Submit   func(ctx context.Context, project string, d model.Draft) (string, []string, error)
	Note     func(ctx context.Context, text string) error
	// Send delivers the follow ask; nil when notify is off.
	Send func(ctx context.Context, q ask.Ask) error
}

// table adapts the store to the watch's ctx-taking table.
type table struct{ s *toolver.Store }

func (t table) Get(_ context.Context, tool string) (string, error) { return t.s.Get(tool) }
func (t table) Set(_ context.Context, tool, version string) error  { return t.s.Set(tool, version) }

// Assemble builds the daemon's tool version work: a Runner of the onboarding
// ask, the release watch and the planner (in that order, each failing alone),
// and the Views for `foreman tools` and `foreman status`.
func Assemble(d Deps) (*Runner, *Views) {
	store := toolver.NewStore(d.Global, d.Clock)
	watch := toolmise.New(toolmise.Config{Clock: d.Clock, Mise: d.Mise, Table: table{store}, Hook: d.Hook,
		StatePath: filepath.Join(d.Home, "tools-watch.json"), PostInstall: d.PostInstall, Note: d.Note})
	asker := &Asker{Store: store, Book: ownerask.AskBook{Dir: ownerask.AskBookDir(d.Home)}, DB: d.Global, Clock: d.Clock, Send: d.Send}
	planner := toolver.New(toolver.Deps{Clock: d.Clock, Store: store, Projects: d.Projects, ReadMise: d.ReadMise,
		Submit: d.Submit, Open: toolver.OpenIn(d.Work), Note: d.Note})
	runner := NewRunner(d.Clock, []Step{
		{Name: "跟随询问", Run: func(ctx context.Context) error { return asker.Tick(ctx, d.Projects()) }},
		{Name: "发布检测", Run: watch.Tick},
		{Name: "版本跟随", Run: planner.Run},
	})
	return runner, &Views{Store: store, Projects: d.Projects, Watch: watch, Runner: runner, Clock: d.Clock}
}
