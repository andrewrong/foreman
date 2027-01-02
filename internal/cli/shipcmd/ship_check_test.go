package shipcmd_test

import (
	"bytes"
	"context"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/shipcmd"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops/ship"
	"github.com/andrewrong/foreman/internal/ops/ship/gate"
)

// stubGates records each gate call with the files of the merged tree it saw.
type stubGates struct {
	dir   string
	calls []string
}

func (s *stubGates) SetDir(dir string) { s.dir = dir }
func (s *stubGates) see(n string) {
	fs, _ := filepath.Glob(filepath.Join(s.dir, "a", "*.go"))
	s.calls = append(s.calls, n+" "+strings.ReplaceAll(strings.Join(fs, ","), filepath.Join(s.dir, "a")+"/", ""))
}
func (s *stubGates) Red(_ context.Context, b ship.Branch) error { s.see("red " + b.Name); return nil }
func (s *stubGates) Fast(context.Context, ship.GateInput) error { s.see("fast"); return nil }
func (s *stubGates) Slow(context.Context, ship.GateInput) error { s.see("slow"); return nil }

// test:ship-check-command (D-519, D-604): `ship --check` from a linked worktree checks its branch plus --with
// branches: a red check per branch, fast and slow gates on the merged tree, a verdict per gate, nothing pushed.
func TestShipCheckCommand(t *testing.T) {
	t.Parallel()
	e := newShipEnv(t)
	e.shipTwo()
	stub, wt := &stubGates{}, filepath.Join(clitest.ShortHome(t), "wt")
	e.git(e.repo, "worktree", "add", "-q", wt, "task/feature")
	before, args := e.git(e.remote, "for-each-ref"), []string{"--dir", wt, "--check", "--skip", "deadcode", "--skip", "advisor", "--with", "task/other"}
	var o bytes.Buffer
	code := shipcmd.RunHome(e.home, clock.NewFake(time.Unix(1_800_000_000, 0)), func(gate.Config) ship.Gates { return stub }, args, &o, &o)
	out := o.String()
	for _, w := range []string{"merged task/feature", "merged task/other", "gate red: PASS", "gate merge: PASS", "gate fast: PASS", "gate slow: PASS", "check OK"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q (exit %d) in:\n%s", w, code, out)
		}
	}
	slices.Sort(stub.calls)
	if got := strings.Join(stub.calls, "|"); got != "fast a.go,b.go,c.go|red task/feature a.go|red task/other a.go|slow a.go,b.go,c.go" {
		t.Errorf("gate calls %q", got)
	}
	if after := e.git(e.remote, "for-each-ref"); after != before || e.deployReqs != 0 || strings.Contains(out, "would push") {
		t.Errorf("check wrote to the remote or queued a deploy (%d):\n%s\n->\n%s", e.deployReqs, before, after)
	}
}
