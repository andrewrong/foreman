package gate

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/ops/ship"
)

// relevant vets and tests the packages the merge changed, their direct
// dependents, and the repo-level checks (repocheck, spec); e2e runs in CI.
func (g *Gate) relevant(ctx context.Context, in ship.GateInput) error {
	mod, err := g.sh(ctx, g.Dir, nil, "go", "list", "-m")
	if err != nil {
		return fmt.Errorf("go list -m: %w", err)
	}
	mod = strings.TrimSpace(mod)
	diff, err := g.git(ctx, "diff", "--name-only", in.Base+"..HEAD", "--", "*.go")
	if err != nil {
		return fmt.Errorf("git diff: %w", err)
	}
	changed := map[string]bool{}
	for _, f := range strings.Fields(diff) {
		if d := path.Dir(f); d != "." && g.exists(d) {
			changed[mod+"/"+d] = true
		} else if d == "." {
			changed[mod] = true
		}
	}
	pkgs := map[string]bool{}
	for p := range changed {
		pkgs[p] = true
	}
	if len(changed) > 0 {
		list, err := g.sh(ctx, g.Dir, nil, "go", "list", "-f", `{{.ImportPath}} {{join .Imports " "}} {{join .TestImports " "}}`, "./...")
		if err != nil {
			return fmt.Errorf("go list: %w\n%s", err, list)
		}
		for _, l := range strings.Split(list, "\n") {
			f := strings.Fields(l)
			for i := 1; i < len(f); i++ {
				if changed[f[i]] {
					pkgs[f[0]] = true
					break
				}
			}
		}
	}
	for _, extra := range []string{"internal/repocheck", "internal/spec"} {
		if g.exists(extra) {
			pkgs[mod+"/"+extra+"/..."] = true
		}
	}
	var args []string
	for p := range pkgs {
		if !strings.Contains(p, "internal/app/e2e") {
			args = append(args, p)
		}
	}
	if len(args) == 0 {
		return nil
	}
	sort.Strings(args)
	env := []string{"GOMAXPROCS=2"}
	if err := g.step(ctx, "go vet (relevant)", env, "go", append([]string{"vet"}, args...)...); err != nil {
		return err
	}
	if err := g.step(ctx, "go test (relevant)", env, "go", append([]string{"test"}, args...)...); err != nil {
		return err
	}
	return nil
}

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
