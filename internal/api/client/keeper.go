package client

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/andrewrong/foreman/internal/api/server"
)

// KeeperNotice sends text to the owner through foremand's notify path.
func KeeperNotice(ctx context.Context, socket, text string) error {
	_, err := post(ctx, socket, server.KeeperNoticePath, server.KeeperNotice{Text: text})
	return err
}

// KeeperAsk opens a structured ask of the keeper (D-136); asking twice with the
// same id is fine.
func KeeperAsk(ctx context.Context, socket string, a server.KeeperAsk) error {
	_, err := post(ctx, socket, server.KeeperAskPath, a)
	return err
}

// KeeperAnswer is the option the owner chose for ask id, "" while it is open.
func KeeperAnswer(ctx context.Context, socket, id string) (string, error) {
	var r server.KeeperAnswer
	err := call(ctx, socket, http.MethodGet, server.KeeperAnswerPath+"?id="+url.QueryEscape(id), nil, &r)
	return r.Option, err
}

// KeeperCI is the state of the newest run of each named workflow of a commit
// (none named: the one called "test"): green, pending, failed or none.
func KeeperCI(ctx context.Context, socket, repo, sha string, workflows ...string) (string, error) {
	var r server.KeeperState
	q := url.Values{"repo": {repo}, "sha": {sha}}
	if len(workflows) > 0 {
		q.Set("workflows", strings.Join(workflows, ","))
	}
	err := call(ctx, socket, http.MethodGet, server.KeeperCIPath+"?"+q.Encode(), nil, &r)
	return r.State, err
}

// KeeperLive reports a good deploy of commit to foremand and returns the titles
// of the requirements it made live (D-331).
func KeeperLive(ctx context.Context, socket, repo, commit string, history []string) ([]string, error) {
	var r server.KeeperLiveReply
	err := call(ctx, socket, http.MethodPost, server.KeeperLivePath, server.KeeperLive{Repo: repo, Commit: commit, History: history}, &r)
	return r.Titles, err
}

// KeeperDeployFailed tells foremand that a service stays behind its merged
// target because its deploy failed (D-415).
func KeeperDeployFailed(ctx context.Context, socket string, f server.KeeperDeployFailed) error {
	return call(ctx, socket, http.MethodPost, server.KeeperDeployFailedPath, f, &struct{}{})
}
