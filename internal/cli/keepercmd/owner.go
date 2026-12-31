package keepercmd

import (
	"context"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// socketOwner is deploy.Owner over foremand's Unix-socket API: foremand sends
// the keeper's notices and asks to the owner and keeps the answers.
type socketOwner struct{ socket string }

func (o socketOwner) Notice(ctx context.Context, text string) error {
	return client.KeeperNotice(ctx, o.socket, text)
}

func (o socketOwner) Ask(ctx context.Context, a ask.Ask) error {
	k := server.KeeperAsk{ID: a.ID, Category: a.Category, Title: a.Title, Situation: a.Situation, What: a.What,
		Changes: a.Changes, Checked: a.Checked, Recommended: a.Recommended}
	for _, opt := range a.Options {
		k.Options = append(k.Options, server.KeeperOption{ID: opt.ID, Label: opt.Label, Effect: opt.Effect})
	}
	return client.KeeperAsk(ctx, o.socket, k)
}

func (o socketOwner) Answer(ctx context.Context, id string) (string, error) {
	return client.KeeperAnswer(ctx, o.socket, id)
}

func (o socketOwner) CI(ctx context.Context, repo, sha string, workflows []string) (string, error) {
	return client.KeeperCI(ctx, o.socket, repo, sha, workflows...)
}

func (o socketOwner) Live(ctx context.Context, repo, commit string, history []string) ([]string, error) {
	return client.KeeperLive(ctx, o.socket, repo, commit, history)
}

// DeployFailed tells the owner windows about a service that stays behind (D-415).
func (o socketOwner) DeployFailed(ctx context.Context, f deploy.DeployFailure) error {
	return client.KeeperDeployFailed(ctx, o.socket, server.KeeperDeployFailed{Service: f.Service, Repo: f.Repo, Reason: f.Reason,
		Command: f.Command, Since: f.Since, Attempts: f.Attempts, Permanent: f.Permanent})
}
