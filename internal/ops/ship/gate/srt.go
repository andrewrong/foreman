package gate

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// srt runs the real-sandbox tests; each must PASS, a skip or a missing test
// fails (owner 2026-12-01).
func (g *Gate) srt(ctx context.Context) error {
	if len(g.SRT.Tests) == 0 {
		g.say("WARN: no sandbox tests configured; real-sandbox gate skipped")
		return nil
	}
	re := "^(" + strings.Join(g.SRT.Tests, "|") + ")$"
	args := append([]string{"test", "-count=1", "-p", "1", "-v", "-run", re}, g.SRT.Pkgs...)
	env := append([]string{"GOMAXPROCS=2"}, g.SRT.Env...)
	if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "FOREMAN_TEST_GO_ROOT=") }) {
		// The sandbox tests read the toolchain from the Go root, as ship.sh passed it.
		if root, err := g.sh(ctx, g.Dir, nil, "go", "env", "GOROOT"); err == nil && strings.TrimSpace(root) != "" {
			env = append(env, "FOREMAN_TEST_GO_ROOT="+strings.TrimSpace(root))
		}
	}
	out, runErr := g.sh(ctx, g.Dir, env, "go", args...)
	var bad []string
	for _, t := range g.SRT.Tests {
		if !strings.Contains(out, "--- PASS: "+t+" ") {
			bad = append(bad, t)
		}
	}
	if runErr != nil || len(bad) > 0 {
		g.say("%s", lastLines(out, 40))
		return fmt.Errorf("sandbox tests not passed (failed, skipped or missing): %s", strings.Join(bad, " "))
	}
	return nil
}
