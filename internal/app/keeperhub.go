package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/resource/gate"
)

// keeperHooks is what the keeper process may ask of foremand (D-136): send a
// notice or a structured ask through the normal notify path (secrets-only
// check, D-132), read an ask's answer back, and read the CI state of a commit
// through forge. n is nil when notify is off: notices and asks are then
// accepted and dropped, so the keeper does not retry forever; its own log
// still has them.
func (a *App) keeperHooks(n *notifywire.Channel, home string, clk clock.Clock) *server.KeeperHooks {
	book := ownerask.AskBook{Dir: ownerask.AskBookDir(home)}
	return &server.KeeperHooks{
		Notice: func(ctx context.Context, text string) error {
			if n == nil {
				return nil
			}
			return n.SendText(ctx, text)
		},
		Ask: func(ctx context.Context, k server.KeeperAsk) error {
			q := ask.Ask{ID: k.ID, HItem: "keeper", Subject: "keeper", What: k.What, Changes: k.Changes, Checked: k.Checked,
				Category: k.Category, Title: k.Title, Situation: k.Situation, Recommended: k.Recommended}
			for _, o := range k.Options {
				q.Options = append(q.Options, ask.Option{ID: o.ID, Label: o.Label, Effect: o.Effect})
			}
			send, err := book.Open(q)
			if err != nil || !send || n == nil {
				return err
			}
			if err := n.SendAsk(ctx, q); err != nil {
				return err
			}
			return book.MarkSent(q.ID)
		},
		Live: a.keeperLive,
		DeployFailed: failure.DeployFailed{Global: a.Stores.Global, Home: home,
			Main: func(ctx context.Context, text string) error { return a.addMainNote(ctx, clk, text) },
			Project: func(repo string) (string, bool) {
				if a.live == nil {
					return "", false
				}
				p, ok := a.live.Repos[repo]
				return p, ok
			}}.Tell,
		Answer: func(_ context.Context, id string) (string, error) { return book.Answer(id) },
		CI: func(ctx context.Context, repo, sha string, workflows []string) (string, error) {
			owner, name, ok := strings.Cut(repo, "/")
			if !ok || sha == "" {
				return "", fmt.Errorf("ci: repo %q or commit %q is not valid", repo, sha)
			}
			return a.Ops.CIWorkflowsState(ctx, ops.Call{Priority: gate.P1, Caller: gate.Caller{Role: "foreman"}}, ops.Repo{Owner: owner, Name: name}, sha, workflows)
		},
	}
}
