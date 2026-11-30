package check

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:l0-affected-packages (D-100 ②), reverse lookup: a changed directory
// affects its own package and every package that lists it in Deps,
// TestImports or XTestImports, and nothing else.
func TestL0AffectedPackagesLookup(t *testing.T) {
	t.Parallel()
	list := `{"ImportPath":"m/a","Module":{"Path":"m"}}
{"ImportPath":"m/b","Module":{"Path":"m"},"Deps":["fmt","m/a"]}
{"ImportPath":"m/c","Module":{"Path":"m"},"TestImports":["testing","m/a"]}
{"ImportPath":"m/d","Module":{"Path":"m"},"XTestImports":["m/a"]}
{"ImportPath":"m/e","Module":{"Path":"m"},"Deps":["fmt"]}
{"ImportPath":"m","Module":{"Path":"m"},"Deps":["m/e"]}`
	got, err := AffectedPackages([]byte(list), []string{"a/a.go", "README.md", "e/testdata/x.txt"})
	if err != nil || !slices.Equal(got, []string{"./a", "./b", "./c", "./d"}) {
		t.Fatalf("changed a/a.go: %q, %v", got, err)
	}
	got, _ = AffectedPackages([]byte(list), []string{"e/e.go"})
	if !slices.Equal(got, []string{".", "./e"}) {
		t.Errorf("changed e/e.go: %q (the root package imports e)", got)
	}
	got, _ = AffectedPackages([]byte(list), []string{"main.go"})
	if !slices.Equal(got, []string{"."}) {
		t.Errorf("changed main.go: %q", got)
	}
	if got, _ = AffectedPackages([]byte(list), []string{"docs/a.md"}); len(got) != 0 {
		t.Errorf("no .go file changed, got %q", got)
	}
}

// writeFiles commits files (creating directories) as the coder.
func (w *world) writeFiles(files map[string]string) {
	w.t.Helper()
	for name, body := range files {
		p := filepath.Join(w.sess.Dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			w.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	w.commit(nil)
}

// The stage runs `go list` in the L0 sandbox path, expands the placeholder to
// the affected packages, skips the command when none is affected and falls back
// to ./... on an l0_full_on match.
func TestL0AffectedPackages(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.writeFiles(map[string]string{
		"pa/a.go": "package pa\n\nfunc A() int { return 1 }\n",
		"pb/b.go": "package pb\n\nimport \"example.test/sum/pa\"\n\nfunc B() int { return pa.A() }\n",
	})
	// The command prints its arguments and fails, so they show in the log tail.
	req := func() Request {
		r := w.req()
		r.Commands = [][]string{{"sh", "-c", `echo "pkgs: $*"; exit 1`, "sh", AffectedPlaceholder}}
		r.FullOn = []string{"go.mod", ".golangci.yml"}
		return r
	}
	run := func() model.Event {
		t.Helper()
		ev, err := Run(ctx, w.env, req())
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}

	ev := run()
	if ev.Name != model.EventCheckFail || !strings.Contains(ev.LogTail+"\n", "pkgs: ./pa ./pb\n") {
		t.Fatalf("whole change in pa, %+v: want ./pa ./pb (pc is unrelated)", ev)
	}

	w.writeFiles(map[string]string{"pc/c.go": "package pc\n\nfunc C() int { return 3 }\n"})
	if ev = run(); !strings.Contains(ev.LogTail+"\n", "pkgs: ./pa ./pb ./pc\n") {
		t.Errorf("pa, pb, pc changed in the PR: %q", ev.LogTail)
	}

	w.writeFiles(map[string]string{".golangci.yml": "version: 2\n"})
	if ev = run(); !strings.Contains(ev.LogTail, "l0_full_on matched .golangci.yml") || !strings.Contains(ev.LogTail+"\n", "pkgs: ./...\n") {
		t.Errorf("l0_full_on glob hit must give ./...: %q", ev.LogTail)
	}
}

func TestL0AffectedPackagesNoneAffectedSkipsCommand(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.writeFiles(map[string]string{"NOTES.md": "notes\n"})
	r := w.req()
	r.Commands = [][]string{{"sh", "-c", "exit 1", "sh", AffectedPlaceholder}} // would fail if it ran
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("a PR without .go files affects no package: %+v, %v", ev, err)
	}
}
