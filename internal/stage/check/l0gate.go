package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// L0State is what the L0 script records about its last run (D-222): whether it
// passed and the hash of the working tree it ran over.
type L0State struct {
	Pass bool   `json:"pass"`
	Tree string `json:"tree"`
	// Unavailable is why the script could not run at all (foreman not
	// executable in the sandbox, an unreadable plan): a broken wiring, not a
	// verdict, so the result check lets the result through with a warning.
	Unavailable string `json:"unavailable,omitempty"`
	// Failed names the commands that failed in the last run (toolKey of each);
	// an l0_waiver must name each of them (D-224 3, D-673).
	Failed []string `json:"failed,omitempty"`
}

// toolKey is how a waiver names a command: the command line up to the word that
// says what it does ("pnpm install", "pnpm exec vitest", "uv run --frozen
// pytest", "go vet"), so that excusing one command of a tool does not excuse
// its others (D-673). It is a literal part of the command line, so a reason
// that quotes the command names it. Any other program goes by its base name.
func toolKey(argv []string) string {
	for i, a := range argv {
		name := filepath.Base(a)
		rest := argv[i+1:]
		switch name {
		case "golangci-lint", "go-arch-lint":
			return name
		case "go":
			if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
				return "go " + rest[0]
			}
		case "pnpm", "npm", "yarn", "bun", "uv", "cargo", "make", "npx":
			return commandKey(name, rest)
		case "sh", "bash": // a script file says what runs; a -c line stays under the shell
			if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") && !strings.ContainsAny(rest[0], " \n") {
				return name + " " + rest[0]
			}
		}
	}
	if len(argv) == 0 {
		return ""
	}
	return filepath.Base(argv[0])
}

// commandKey is name followed by args up to its subcommand, and for a
// subcommand that runs something else (exec, run, x, dlx) up to that too.
func commandKey(name string, args []string) string {
	words := []string{name}
	for i := 0; i < len(args); i++ {
		words = append(words, args[i])
		switch args[i] {
		case "--dir", "-C", "--filter", "-F", "--prefix", "--cwd", "--directory", "--project":
			if i+1 < len(args) { // the flag's value is not the subcommand
				i++
				words = append(words, args[i])
			}
		case "exec", "run", "x", "dlx":
		default:
			if !strings.HasPrefix(args[i], "-") {
				return strings.Join(words, " ")
			}
		}
	}
	return name
}

// unnamed returns the failed commands the waiver does not mention, quoted.
func unnamed(waiver string, failed []string) []string {
	w := strings.ToLower(waiver)
	var out []string
	for _, f := range failed {
		if !strings.Contains(w, strings.ToLower(f)) {
			out = append(out, "`"+f+"`")
		}
	}
	return out
}

// git runs git in repo (extra env entries in env) and returns its stdout.
func git(ctx context.Context, repo string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// gitOut is the trimmed stdout of a git command, "" when it fails.
func gitOut(ctx context.Context, repo string, args ...string) string {
	out, err := git(ctx, repo, nil, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// changedFiles are the files the session has changed relative to base:
// committed, staged or edited (git diff against base) and new untracked ones.
// The repository's own "ignore" setting must not drop a moved submodule pointer
// (see workspace/git.SeeAll, which this session-side git does not go through).
func changedFiles(ctx context.Context, repo, base string) ([]string, error) {
	diff, err := git(ctx, repo, nil, "diff", "--ignore-submodules=none", "--name-only", "--no-renames", "-z", base)
	if err != nil {
		return nil, err
	}
	untracked, err := git(ctx, repo, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	for _, f := range strings.Split(string(diff)+string(untracked), "\x00") {
		if f != "" && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	return files, nil
}

// TreeHash is the git tree of the whole working tree (tracked, modified and
// new files, ignored ones left out), through a scratch index in scratch, so
// the repository's own index and commits are untouched. It does not depend on
// what is committed: the same files hash the same before and after a commit.
func TreeHash(ctx context.Context, repo, scratch string) (string, error) {
	idx := filepath.Join(scratch, "l0-check.index")
	defer os.Remove(idx)
	env := []string{"GIT_INDEX_FILE=" + idx}
	_, _ = git(ctx, repo, env, "read-tree", "HEAD") // an unborn HEAD starts empty
	if _, err := git(ctx, repo, env, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	// "add -A" leaves a moved submodule pointer out under "ignore = all" (D-701).
	moved, err := git(ctx, repo, env, "diff-files", "-z", "--name-only", "--ignore-submodules=dirty")
	if err == nil && len(moved) > 0 {
		_, err = git(ctx, repo, env, append([]string{"update-index", "--add", "--remove", "--"}, strings.Split(strings.TrimSuffix(string(moved), "\x00"), "\x00")...)...)
	}
	if err != nil {
		return "", err
	}
	out, err := git(ctx, repo, env, "write-tree")
	return strings.TrimSpace(string(out)), err
}

// L0Gate holds a coder's result to the L0 script (D-222). runDir is the run
// directory; waiver is the result's l0_waiver. It returns a problem to report
// when the script has not passed on the current tree and there is no waiver,
// or a warning when the script could not run at all (the gate then degrades to
// advice, D-222 ⑥). A run without a script plan, a project without L0
// commands, and a tree that cannot be hashed are not held to it.
func L0Gate(ctx context.Context, runDir, waiver string) (problem, warning string) {
	raw, err := os.ReadFile(filepath.Join(runDir, L0PlanFile))
	if err != nil {
		return "", ""
	}
	var req ScriptRequest
	if json.Unmarshal(raw, &req) != nil || !req.Enforce {
		return "", ""
	}
	var st L0State
	data, rerr := os.ReadFile(filepath.Join(runDir, L0StateFile))
	haveState := rerr == nil && json.Unmarshal(data, &st) == nil
	if haveState && st.Unavailable != "" {
		return "", "the L0 script was unavailable (" + st.Unavailable + "), so the result is not held to it"
	}
	if strings.TrimSpace(waiver) != "" {
		if haveState && !st.Pass {
			if missing := unnamed(waiver, st.Failed); len(missing) > 0 {
				return "`l0_waiver` passes only when it names the failing command as written here, every one of them: " + strings.Join(missing, ", ") +
					" (a tool name alone, such as \"pnpm\", does not count). For each say why it is environmental or unrelated to your change; otherwise fix it and rerun $FOREMAN_L0_CHECK", ""
			}
		}
		return "", ""
	}
	cur, err := TreeHash(ctx, req.Repo, runDir)
	if err != nil {
		return "", ""
	}
	var why string
	switch {
	case !haveState:
		why = "it has not been run"
	case !st.Pass:
		why = "its last run failed"
	case st.Tree != "" && st.Tree != cur:
		why = "the code changed after its last passing run"
	default:
		return "", ""
	}
	return "the project's L0 checks have not passed on the current code (" + why + "): run $FOREMAN_L0_CHECK, fix what it reports and rerun until it passes; " +
		"if a failure is environmental or unrelated to your change, set `l0_waiver` in result.json to a short reason instead", ""
}
