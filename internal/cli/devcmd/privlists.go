package devcmd

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// checkLists is "foreman privguard lists": every word list judged as the
// privacy gate judges it (D-714). It prints how many words each list read has,
// the file, the line and the kind of each problem, and the projects without a
// list (D-721); nothing of a list's text. Exit 1: there are problems; a warning
// (a line that may be a word but probably matches nothing, D-718) is none.
func checkLists(stdout, stderr io.Writer) int {
	home, err := clicore.ForemanHome()
	if err != nil {
		fmt.Fprintf(stderr, "foreman privguard lists: %v\n", err)
		return 2
	}
	global := app.TermsPath(home)
	projects := filepath.Join(filepath.Dir(global), schema.ProjectsDir)
	own, err := filepath.Glob(filepath.Join(projects, "*"+schema.ProjectTermsSuffix))
	if err != nil {
		fmt.Fprintf(stderr, "foreman privguard lists: %v\n", err)
		return 2
	}
	code := 0
	for _, path := range append([]string{global}, own...) {
		name, err := filepath.Rel(home, path)
		if err != nil {
			name = filepath.Base(path)
		}
		say := func(line int, kind string) {
			code = 1
			fmt.Fprintf(stdout, "%s:%d: %s\n", filepath.ToSlash(name), line, kind)
		}
		problems, err := leaks.ListProblems(path)
		if err != nil {
			say(0, "cannot be read")
			continue
		}
		if words, err := privguard.LoadTerms(path); err == nil && privguard.StateOfTerms(path) != privguard.TermsMissing {
			fmt.Fprintf(stdout, "%s：%d 个词\n", filepath.ToSlash(name), len(words))
		}
		for _, p := range problems {
			say(p.Line, p.Kind)
		}
		warnings, _ := leaks.ListWarnings(path) // read just above
		for _, w := range warnings {
			fmt.Fprintf(stdout, "%s:%d: warning: %s\n", filepath.ToSlash(name), w.Line, w.Kind)
		}
		if path == global && len(problems) == 0 && privguard.StateOfTerms(path) != privguard.TermsFilled {
			say(0, "no word")
		}
	}
	if without := withoutList(projects, own); len(without) > 0 {
		fmt.Fprintf(stdout, "没有自己词表的项目：%s\n", strings.Join(without, "、"))
	}
	return code
}

// withoutList names the projects configured in dir that have none of the lists.
func withoutList(dir string, lists []string) []string {
	const ext = ".toml"
	configs, _ := filepath.Glob(filepath.Join(dir, "[^.]*"+ext)) // a fixed pattern
	var out []string
	for _, c := range configs {
		if project := strings.TrimSuffix(c, ext); !slices.Contains(lists, project+schema.ProjectTermsSuffix) {
			out = append(out, filepath.Base(project))
		}
	}
	return out
}
