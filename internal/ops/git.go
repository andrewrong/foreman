package ops

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/privguard"
)

// Git runs git in dir with a scrubbed environment plus extra variables and
// returns its standard output.
func Git(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	args = SeeAll(args)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(privguard.ScrubbedGitEnv(), "HOME="+os.Getenv("HOME"), "GIT_OPTIONAL_LOCKS=0")
	cmd.Env = append(cmd.Env, extraEnv...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// SeeAll returns args with the options that stop a repository from hiding a
// change from a git diff, log or status: a submodule's "ignore = all", rename
// detection in a list of names, and diff drivers (D-701; ops does not use the
// workspace module, which has the same rule).
func SeeAll(args []string) []string {
	if len(args) == 0 {
		return args
	}
	add := []string{"--ignore-submodules=none"}
	switch args[0] {
	case "diff", "diff-tree", "log", "show":
		add = append(add, "--no-ext-diff", "--no-textconv")
		if slices.Contains(args, "--name-only") || slices.Contains(args, "--name-status") {
			add = append(add, "--no-renames")
		}
	case "status":
	default:
		return args
	}
	return slices.Insert(slices.Clone(args), 1, add...)
}

// Repo is a located repository.
type Repo struct {
	Root   string // work tree top
	GitDir string // absolute git directory (per worktree)
}

// Locate finds the repository containing dir.
func Locate(ctx context.Context, dir string) (Repo, error) {
	out, err := Git(ctx, dir, nil, "rev-parse", "--show-toplevel", "--absolute-git-dir")
	if err != nil {
		return Repo{}, fmt.Errorf("not a git repository: %s", dir)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		return Repo{}, fmt.Errorf("unexpected git rev-parse output")
	}
	return Repo{Root: lines[0], GitDir: lines[1]}, nil
}

// TreeHash is the git tree of the whole working tree (tracked, modified and
// new files; ignored ones left out) through a scratch index in the git
// directory, so the repository's own index is untouched. It does not depend on
// what is committed (same algorithm as D-222's L0 state).
func (r Repo) TreeHash(ctx context.Context) (string, error) {
	scratch, err := os.MkdirTemp(r.GitDir, "ops-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index")}
	_, _ = Git(ctx, r.Root, env, "read-tree", "HEAD") // an unborn HEAD starts empty
	if _, err := Git(ctx, r.Root, env, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	// "add -A" leaves a moved submodule pointer out under "ignore = all" (D-701).
	moved, err := Git(ctx, r.Root, env, "diff-files", "-z", "--name-only", "--ignore-submodules=dirty")
	if err == nil && moved != "" {
		_, err = Git(ctx, r.Root, env, append([]string{"update-index", "--add", "--remove", "--"}, strings.Split(strings.TrimSuffix(moved, "\x00"), "\x00")...)...)
	}
	if err != nil {
		return "", err
	}
	out, err := Git(ctx, r.Root, env, "write-tree")
	return strings.TrimSpace(out), err
}

// MergeBase resolves base (a local branch, else origin/<base>) and returns its
// merge-base with HEAD.
func (r Repo) MergeBase(ctx context.Context, base string) (string, error) {
	for _, ref := range []string{base, "origin/" + base} {
		if _, err := Git(ctx, r.Root, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
			continue
		}
		out, err := Git(ctx, r.Root, nil, "merge-base", ref, "HEAD")
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(out), nil
	}
	return "", fmt.Errorf("base branch %q not found (set base in ops.toml or pass --base)", base)
}

// ChangedFiles lists repo-relative slash paths changed since the merge-base,
// including staged, unstaged, deleted and untracked files.
func (r Repo) ChangedFiles(ctx context.Context, mergeBase string) ([]string, error) {
	diff, err := Git(ctx, r.Root, nil, "diff", "--name-only", "-z", mergeBase)
	if err != nil {
		return nil, err
	}
	untracked, err := Git(ctx, r.Root, nil, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	for _, f := range strings.Split(diff+untracked, "\x00") {
		if f != "" && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	return files, nil
}

// IndexTree is the tree git commit would record right now: the index, written
// with write-tree. It differs from TreeHash whenever something is unstaged.
func (r Repo) IndexTree(ctx context.Context) (string, error) {
	out, err := Git(ctx, r.Root, nil, "write-tree")
	return strings.TrimSpace(out), err
}
