package client

import (
	"context"
	"net/http"
	"net/url"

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

// KeeperCI is the state of the newest "test" run of a commit: green, pending,
// failed or none.
func KeeperCI(ctx context.Context, socket, repo, sha string) (string, error) {
	var r server.KeeperState
	q := url.Values{"repo": {repo}, "sha": {sha}}.Encode()
	err := call(ctx, socket, http.MethodGet, server.KeeperCIPath+"?"+q, nil, &r)
	return r.State, err
}
