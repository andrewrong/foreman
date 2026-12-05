package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// npmWorld is an npm-style project whose prepare step installs a dependency
// (here a marker file) that both L0 and the acceptance command need.
func npmWorld(t *testing.T) (*world, Request) {
	t.Helper()
	w := newWorldSeeded(t, nil, map[string]string{"package.json": `{"name":"p"}`, "tsconfig.json": "{}\n", "src/a.ts": "export const a = 1\n"})
	w.commit(map[string]string{"src/a.ts": "export const a = 2\n"})
	prof := model.Profile{Lang: "typescript", Markers: []string{"package.json"}, RequireAlso: []string{"tsconfig.json"}, Exts: []string{".ts"},
		Prepare: [][]string{{"sh", "-c", "mkdir -p node_modules && echo ok > node_modules/dep.installed; echo prepare-ran"}},
		L0:      [][]string{{"sh", "-c", "test -f node_modules/dep.installed && echo l0-ran"}}}
	prof.Full = prof.L0
	r := w.req()
	r.Commands, r.Profiles = nil, []model.Profile{prof}
	return w, r
}

// test:acceptance-runs-with-prepared-dependencies (D-238, D-135): the
// acceptance command sees the dependencies the project's prepare step installs,
// exactly as L0 does, for a package manager other than pnpm; a failing
// acceptance command still fails with the item's id; and the acceptance run
// does not overwrite the L0 log in the Run directory.
func TestAcceptanceRunsWithPreparedDependencies(t *testing.T) {
	t.Parallel()
	t.Run("command sees the installed dependency", func(t *testing.T) {
		t.Parallel()
		w, r := npmWorld(t)
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: "test -f node_modules/dep.installed && echo acc-saw-dep"}}
		ev, err := Run(context.Background(), w.env, r)
		if err != nil || ev.Name != model.EventCheckPass {
			t.Fatalf("event %+v err %v, want check_pass (acceptance must see node_modules)", ev, err)
		}
	})
	t.Run("a failing command still fails the item", func(t *testing.T) {
		t.Parallel()
		w, r := npmWorld(t)
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: "echo boom; exit 3"}}
		ev, err := Run(context.Background(), w.env, r)
		if err != nil || ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "acceptance-A1" ||
			!strings.Contains(ev.LogTail, "[acceptance exit 3]") {
			t.Fatalf("event %+v err %v, want check_fail acceptance-A1", ev, err)
		}
	})
	t.Run("l0 log survives the acceptance run", func(t *testing.T) {
		t.Parallel()
		w, r := npmWorld(t)
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: "echo acc-marker"}}
		if ev, err := Run(context.Background(), w.env, r); err != nil || ev.Name != model.EventCheckPass {
			t.Fatalf("event %+v err %v", ev, err)
		}
		b, err := os.ReadFile(filepath.Join(r.RunDir, L0LogFile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "l0-ran") || strings.Contains(string(b), "acc-marker") {
			t.Errorf("l0.log must hold the L0 output only:\n%s", b)
		}
		ab, err := os.ReadFile(filepath.Join(r.RunDir, AcceptanceLogFile))
		if err != nil || !strings.Contains(string(ab), "acc-marker") {
			t.Errorf("acceptance log: %q %v", ab, err)
		}
	})
}
