package kit

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// repoRoot is the repository root, found from this source file so that the
// test packages below internal/app/e2e do not depend on their depth.
func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
}

// RepoGuardrails reads the base list of the repository's own
// spec/guardrails.yaml (the daemon's config module will do this; the test
// project is treated as foreman itself, so the foreman-scoped globs apply).
func RepoGuardrails(t *testing.T) []model.Guardrail {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(), "spec", "guardrails.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Base []struct{ ID, Glob string } `yaml:"base"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var out []model.Guardrail
	for _, g := range doc.Base {
		out = append(out, model.Guardrail{ID: g.ID, Glob: g.Glob})
	}
	if len(out) == 0 {
		t.Fatal("no guardrails in spec/guardrails.yaml")
	}
	return out
}

// PushMain commits files to the remote's default branch, as the owner or
// another requirement's merge would (base movement for update-branch).
func (f *Fixture) PushMain(files map[string]string, msg string) {
	f.T.Helper()
	ctx := context.Background()
	for name, body := range files {
		p := filepath.Join(f.Work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			f.T.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			f.T.Fatal(err)
		}
	}
	f.Must(f.Git.Run(ctx, f.Work, "add", "-A"))
	f.Must(f.Git.Run(ctx, f.Work, "commit", "-q", "-m", msg))
	f.Must(f.Git.Run(ctx, f.Work, "push", "-q", f.Remote, "HEAD:refs/heads/"+f.TargetName()))
}

// TargetName is the branch the project's PRs are based on: Target, else main.
func (f *Fixture) TargetName() string {
	if f.Target == "" {
		return "main"
	}
	return f.Target
}

// DivergeTarget makes name the project's target branch (D-205) and lets it
// differ from the default branch: name is seed + release.txt, main is seed +
// main-only.txt, and the work tree is left on name, so PushMain pushes there.
func (f *Fixture) DivergeTarget(name string) {
	f.T.Helper()
	ctx := context.Background()
	commit := func(file, msg string) {
		if err := os.WriteFile(filepath.Join(f.Work, file), []byte(msg+"\n"), 0o600); err != nil {
			f.T.Fatal(err)
		}
		f.Must(f.Git.Run(ctx, f.Work, "add", "-A"))
		f.Must(f.Git.Run(ctx, f.Work, "commit", "-q", "-m", msg))
	}
	f.Must(f.Git.Run(ctx, f.Work, "checkout", "-q", "-b", name))
	commit("release.txt", "target only")
	f.Must(f.Git.Run(ctx, f.Work, "push", "-q", f.Remote, "HEAD:refs/heads/"+name))
	f.Must(f.Git.Run(ctx, f.Work, "checkout", "-q", "main"))
	commit("main-only.txt", "default only")
	f.Must(f.Git.Run(ctx, f.Work, "push", "-q", f.Remote, "HEAD:refs/heads/main"))
	f.Must(f.Git.Run(ctx, f.Work, "checkout", "-q", name))
	f.Target = name
}

// GithubUpdateBranch is what GitHub's update-branch does, done for real in the
// local bare remote: a merge commit of the default branch into the PR branch.
// A conflicting merge is an error (GitHub answers 422).
func (f *Fixture) GithubUpdateBranch(branch string) error {
	ctx := context.Background()
	head, err := f.Git.Line(ctx, f.Remote, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	main, err := f.Git.Line(ctx, f.Remote, "rev-parse", "refs/heads/"+f.TargetName())
	if err != nil {
		return err
	}
	out, err := f.Git.Run(ctx, f.Remote, "merge-tree", "--write-tree", "--no-messages", head, main)
	if err != nil {
		return err
	}
	tree, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	merge, err := f.Git.Line(ctx, f.Remote, "commit-tree", tree, "-p", head, "-p", main, "-m", "Merge branch '"+f.TargetName()+"' into "+branch)
	if err != nil {
		return err
	}
	_, err = f.Git.Run(ctx, f.Remote, "update-ref", "refs/heads/"+branch, merge, head)
	return err
}
