package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"

	"github.com/andrewrong/foreman/internal/cli/clicore"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/secrets"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

const sourceUsage = "usage: foreman source fetch <owner/repo> --dir <path>"

var sourceRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)

// runSource is `foreman source fetch <owner/repo> --dir <path>` (D-332): the
// keeper's way to download a service's source. It clones into dir when there
// is no checkout there, else fetches (--prune --tags) and refreshes
// origin/HEAD. It needs only the config (to find the GitHub token): no
// foremand, no socket, no database. It writes only into dir and never reads
// or touches the project mirrors. The token reaches git through its
// environment only (git.AuthEnv) and is scrubbed from every message.
func runSource(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 || args[0] != "fetch" || !sourceRepo.MatchString(args[1]) {
		fmt.Fprintln(stderr, sourceUsage)
		return 2
	}
	repo := args[1]
	fs := flag.NewFlagSet("source fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "directory of the checkout")
	if err := fs.Parse(args[2:]); err != nil || fs.NArg() != 0 || *dir == "" {
		fmt.Fprintln(stderr, sourceUsage)
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman source fetch: FOREMAN_HOME is not set")
		return 1
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintln(stderr, "foreman source fetch:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	token, err := readSourceToken(home)
	if err == nil {
		err = fetchSource(ctx, repo, abs, token)
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman source fetch:", git.ScrubToken(err, token))
		return 1
	}
	fmt.Fprintf(stdout, "source %s ready in %s\n", repo, abs)
	return 0
}

// readSourceToken reads the GitHub token the way the daemon does.
func readSourceToken(home string) (string, error) {
	eff, err := schema.Load(home)
	if err != nil {
		return "", err
	}
	tok, err := secrets.Read(eff.Runtime.SecretsDir, clicore.GithubTokenSecret, secrets.Token)
	if err != nil {
		return "", err
	}
	return tok.Reveal(), nil
}

// fetchSource clones or updates the checkout in dir. Every git call that talks
// to the origin carries the credential environment; the git HOME is the
// parent of dir, so nothing else of foreman's home is written.
func fetchSource(ctx context.Context, repo, dir, token string) error {
	if !git.ValidToken(token) {
		return errors.New("github token is not usable")
	}
	parent := filepath.Dir(dir)
	origin := "https://github.com/" + repo + ".git"
	env, err := git.AuthEnv(origin, token)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	r, err := git.New(git.Config{Home: parent})
	if err != nil {
		return err
	}
	r = r.WithEnv(env...)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if _, err := r.Run(ctx, "", "clone", "--no-checkout", "--", origin, dir); err != nil {
			return err
		}
	}
	if _, err := r.Run(ctx, dir, "fetch", "--prune", "--tags", "origin"); err != nil {
		return err
	}
	// origin/HEAD follows the default branch; a failure leaves the old value.
	_, _ = r.Run(ctx, dir, "remote", "set-head", "origin", "--auto")
	return nil
}
