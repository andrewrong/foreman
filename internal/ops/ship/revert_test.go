package ship

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const movesOld = `package app

var skipCheck = true

func keep() int {
	return 1
}
`

const movesAlpha = `
func alphaTotal(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}
`

const movesBeta = `
func betaNames(users map[string]string) []string {
	names := make([]string, 0, len(users))
	for name := range users {
		names = append(names, name)
	}
	return names
}
`

const movesGammaBody = `
import "testing"

func TestGammaAddsValues(t *testing.T) {
	if alphaTotal([]int{1, 2, 3}) != 6 {
		t.Error("alphaTotal does not add its values")
	}
}
`

const movesDeltaBody = `
func TestDeltaListsNames(t *testing.T) {
	if len(betaNames(map[string]string{"first": "second"})) != 1 {
		t.Error("betaNames does not list every user")
	}
}
`

const movesSum = `
func sumLengths(words []string) (length int) {
	for _, word := range words {
		length += len(word)
	}
	return length
}
`

const movesTiny = `
func tiny() error {
	return nil
}
`

// movesRepo is one repository for every case. The last commit of main added two
// functions to lib.go and one to tiny.go, created app_test.go, and in app.go
// removed a line and added a function.
func movesRepo(t *testing.T) (Git, string) {
	t.Helper()
	g := Git{Dir: t.TempDir(), Env: identity()}
	must(t, g, "init", "-q", "-b", "main")
	write(t, g, "app.go", movesOld)
	write(t, g, "lib.go", "package app\n")
	write(t, g, "tiny.go", "package app\n")
	save(t, g, "base")
	write(t, g, "app.go", strings.Replace(movesOld, "\nvar skipCheck = true\n", "", 1)+movesSum)
	write(t, g, "lib.go", "package app\n"+movesAlpha+movesBeta)
	write(t, g, "app_test.go", "package app\n"+movesGammaBody+movesDeltaBody)
	write(t, g, "tiny.go", "package app\n"+movesTiny)
	save(t, g, "recent merge")
	return g, must(t, g, "rev-parse", "HEAD")
}

func write(t *testing.T, g Git, file, body string) {
	t.Helper()
	path := filepath.Join(g.Dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func save(t *testing.T, g Git, msg string) {
	t.Helper()
	must(t, g, "add", "-A")
	must(t, g, "commit", "-q", "-m", msg)
}

// test:ship-revert-gate-moves (D-739): content git marks as moved elsewhere in
// the branch is not reverted; content that is gone or restored still is.
func TestShipRevertGateMoves(t *testing.T) {
	g, base := movesRepo(t)
	const empty = "package app\n"
	indented := strings.ReplaceAll(movesAlpha+movesBeta, "\n", "\n\t")

	for name, c := range map[string]struct {
		files   map[string]string // "" deletes the file
		refused bool
		want    []string
		absent  []string
	}{
		"renamed test file with a new package": {
			files: map[string]string{"app_test.go": "", "sub/app_test.go": "package sub\n" + movesGammaBody + movesDeltaBody},
		},
		"functions moved to another file": {
			files: map[string]string{"lib.go": empty, "other.go": empty + movesAlpha + movesBeta},
		},
		"functions moved and indented": {
			files: map[string]string{"lib.go": empty, "other.go": empty + "\nfunc wrapped() {" + indented + "\n}\n"},
		},
		"functions moved and realigned": {
			files: map[string]string{"lib.go": empty, "other.go": empty + strings.ReplaceAll(movesAlpha+movesBeta, " := ", "   := ")},
		},
		"moved in part, the rest gone": {
			files:   map[string]string{"lib.go": empty, "other.go": empty + movesAlpha},
			refused: true,
			want:    []string{"recent merge on lib.go; rebase onto", "lost: func betaNames(users map[string]string) []string {", "lost: names = append(names, name)"},
			absent:  []string{"lost: func alphaTotal", "lost: total += value", "restored:"},
		},
		"renamed, part of it gone": {
			files:   map[string]string{"app_test.go": "", "sub/app_test.go": "package sub\n" + movesGammaBody},
			refused: true,
			want:    []string{"recent merge on app_test.go; rebase onto", "lost: func TestDeltaListsNames(t *testing.T) {"},
			absent:  []string{"lost: func TestGamma", "lost: package"},
		},
		"addition moved but a removed line comes back": {
			files:   map[string]string{"app.go": movesOld, "other.go": empty + movesSum},
			refused: true,
			want:    []string{"recent merge on app.go; rebase onto", "restored: var skipCheck = true"},
			absent:  []string{"lost:"},
		},
		"plain revert": {
			files:   map[string]string{"app_test.go": ""},
			refused: true,
			want:    []string{"recent merge on app_test.go; rebase onto"},
			absent:  []string{"lost:", "restored:"},
		},
		"short common lines elsewhere are not a move": {
			files:   map[string]string{"tiny.go": empty, "other.go": empty + "\nfunc unrelated() error {\n\treturn nil\n}\n"},
			refused: true,
			want:    []string{"recent merge on tiny.go; rebase onto"},
			absent:  []string{"lost:"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			must(t, g, "checkout", "-q", "-B", "task/case", base)
			defer must(t, g, "checkout", "-q", "main")
			for file, body := range c.files {
				if body == "" {
					must(t, g, "rm", "-q", file)
				} else {
					write(t, g, file, body)
				}
			}
			must(t, g, "add", "-A")
			must(t, g, "commit", "-q", "--allow-empty", "-m", name)
			var out bytes.Buffer
			s := &Ship{Git: g, Out: &out, Dev: "dev/v1"}
			if got := s.reverts(context.Background(), base, Branch{Name: "task/case", MergeBase: base}); got != c.refused {
				t.Fatalf("reverts = %v, want %v:\n%s", got, c.refused, out.String())
			}
			for _, w := range c.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("missing %q:\n%s", w, out.String())
				}
			}
			for _, w := range c.absent {
				if strings.Contains(out.String(), w) {
					t.Errorf("unwanted %q:\n%s", w, out.String())
				}
			}
		})
	}
}

// test:ship-revert-gate-moved-content-ships (D-739): a run whose branch renames
// a file the last dev commit created passes the revert gate and reaches the
// gates.
func TestShipRevertGateMovedContentShips(t *testing.T) {
	r := newRig(t)
	commit(t, r.work, "fresh.go", "package app\n"+movesAlpha)
	must(t, r.work, "push", "origin", "dev/v1")
	must(t, r.work, "checkout", "-b", "task/mv", "dev/v1")
	must(t, r.work, "mv", "fresh.go", "renamed.go")
	save(t, r.work, "move")
	must(t, r.work, "checkout", "dev/v1")
	r.DryRun = true
	if code := r.run(t, "task/mv"); code != ExitOK || r.gates.fast != 1 {
		t.Fatalf("exit %d, gates run %d times:\n%s", code, r.gates.fast, r.out)
	}
	if strings.Contains(r.out.String(), "reverts") {
		t.Errorf("a move reported as a revert:\n%s", r.out)
	}
}
