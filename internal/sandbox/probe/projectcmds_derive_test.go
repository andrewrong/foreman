package probe

import (
	"errors"
	"slices"
	"testing"
)

// test:project-real-commands-derived (D-383): the per-project probe runs what
// the project's own check would run, derived from its files: a tsx project
// gets npm ci and one tsx test file, a project without them gets nothing.
func TestProjectRealCommandsDerived(t *testing.T) {
	t.Parallel()
	read := func(p string) (string, error) {
		if p == "package.json" {
			return `{"devDependencies":{"tsx":"^4"}}`, nil
		}
		return "", errors.New("absent")
	}
	files := []string{"package.json", "package-lock.json", "tests/b.test.ts", "tests/a.test.ts", "src/x.ts"}
	got := realCommands(files, read)
	if len(got) != 2 || !slices.Equal(got[1].argv, []string{"npx", "tsx", "--test", "tests/a.test.ts"}) ||
		!slices.Equal(got[0].argv, []string{"npm", "ci", "--offline", "--ignore-scripts"}) {
		t.Fatalf("commands %+v, want npm ci and tsx on the first test file", got)
	}
	if got := realCommands([]string{"go.mod", "main.go"}, read); got != nil {
		t.Errorf("a go project got %+v, want none", got)
	}
	if got := realCommands([]string{"package.json", "package-lock.json", "src/x.ts"}, read); got != nil {
		t.Errorf("a project without test files got %+v, want none", got)
	}
}
