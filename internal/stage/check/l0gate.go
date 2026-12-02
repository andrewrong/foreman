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
	// an l0_waiver must name one of them (D-224 3).
	Failed []string `json:"failed,omitempty"`
}

// toolKey is how a waiver names a command: the tool's base name, and for the
// go tool its subcommand ("go vet", "golangci-lint", "go-arch-lint").
func toolKey(argv []string) string {
	for i, a := range argv {
		name := filepath.Base(a)
		switch name {
		case "golangci-lint", "go-arch-lint":
			return name
		case "go":
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				return "go " + argv[i+1]
			}
		}
	}
	if len(argv) == 0 {
		return ""
	}
	return filepath.Base(argv[0])
}

// waiverNames reports whether the waiver mentions one of the failed commands.
func waiverNames(waiver string, failed []string) bool {
	w := strings.ToLower(waiver)
	for _, f := range failed {
		if strings.Contains(w, strings.ToLower(f)) {
			return true
		}
	}
	return false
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
func changedFiles(ctx context.Context, repo, base string) ([]string, error) {
	diff, err := git(ctx, repo, nil, "diff", "--name-only", "--no-renames", "-z", base)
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
		if haveState && !st.Pass && len(st.Failed) > 0 && !waiverNames(waiver, st.Failed) {
			return "`l0_waiver` must give a reason that names the failing command (" + strings.Join(st.Failed, ", ") +
				"): say which command fails and why it is environmental or unrelated to your change; otherwise fix it and rerun $FOREMAN_L0_CHECK", ""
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
