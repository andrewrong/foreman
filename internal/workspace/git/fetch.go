package git

import (
	"context"
	"net/url"
	"strings"
)

// GitHubFetcher returns the fetch of an owner's project directory with token
// (D-647). It fetches branch in dir only when the directory's effective origin
// is the https URL of repo (owner/name) on github.com. done is false, with
// nothing fetched, for any other origin, no origin or an unusable token: the
// caller then fetches without a credential. home is the HOME of that git, so no
// file of the user's is consulted. Submodules are not fetched: the header would
// reach other repositories of the host.
func GitHubFetcher(home, token string) func(ctx context.Context, repo, dir, branch string) (done bool, err error) {
	return func(ctx context.Context, repo, dir, branch string) (bool, error) {
		return fetchGitHub(ctx, home, token, repo, dir, branch)
	}
}

func fetchGitHub(ctx context.Context, home, token, repo, dir, branch string) (bool, error) {
	if !ValidToken(token) {
		return false, nil
	}
	r, err := New(Config{Home: home})
	if err != nil {
		return false, err
	}
	origin, err := r.Line(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return false, nil // no origin: the plain fetch says so
	}
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || !strings.EqualFold(u.Host, "github.com") ||
		!strings.EqualFold(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), repo) {
		return false, nil
	}
	env, err := AuthEnv(origin, token)
	if err != nil || env == nil { // not https
		return false, err
	}
	_, err = r.WithEnv(env...).Run(ctx, dir, "fetch", "--quiet", "--no-recurse-submodules", "origin", branch)
	return true, ScrubToken(err, token)
}
