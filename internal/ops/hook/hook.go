// Package hook implements "foreman hook <name>" (D-225): Claude Code hook
// handlers. Today only pre-commit, which refuses a git commit until verify has
// passed on the current tree.
package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/andrewrong/foreman/internal/ops"
)

// Exit codes: Claude Code treats 2 as "block, show stderr to the model".
const (
	Allow = 0
	Block = 2
)

type input struct {
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
	Cwd string `json:"cwd"`
}

// gitCommit matches "git commit" in command position, with optional global
// options (-C dir, -c k=v) between.
var gitCommit = regexp.MustCompile(`(?:^|[;&|(\n]\s*|\s)git(?:\s+-[Cc]\s+\S+)*\s+commit(?:\s|$)`)

// PreCommit reads the hook JSON from in and returns Allow or Block. dir is the
// fallback directory when the JSON has no cwd.
func PreCommit(ctx context.Context, in io.Reader, dir string, stderr io.Writer) int {
	var msg input
	if err := json.NewDecoder(in).Decode(&msg); err != nil || !gitCommit.MatchString(msg.ToolInput.Command) {
		return Allow
	}
	if msg.Cwd != "" {
		dir = msg.Cwd
	}
	repo, err := ops.Locate(ctx, dir)
	if err != nil {
		return Allow
	}
	cfg, err := ops.Load(repo.Root)
	if errors.Is(err, ops.ErrNoConfig) {
		return Allow
	}
	if err != nil {
		fmt.Fprintf(stderr, "commit blocked: %v\n", err)
		return Block
	}
	st, ok := ops.ReadState(repo.StateDir(cfg))
	cur, terr := repo.IndexTree(ctx) // what git commit would record
	switch {
	case terr != nil:
		return Allow // cannot judge; do not block on our own fault
	case !ok:
		fmt.Fprintln(stderr, "commit blocked: foreman verify has not been run; run `foreman verify` first")
	case !st.Pass:
		fmt.Fprintln(stderr, "commit blocked: the last foreman verify failed; fix it and run `foreman verify` again")
	case st.Tree != cur:
		fmt.Fprintln(stderr, "commit blocked: the staged content is not the tree foreman verify tested (code changed since, or part of it is unstaged); run `git add -A` or `foreman verify` again")
	default:
		return Allow
	}
	return Block
}
