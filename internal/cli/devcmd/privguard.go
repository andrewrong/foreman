package devcmd

import (
	"context"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

const privguardUsage = "usage: foreman privguard scan <dir> | lists"

// Privguard is "foreman privguard scan <dir>": the privacy check of a first
// publication (D-483), run by the owner before the first push of a new project
// leaves the machine, and "foreman privguard lists" (D-714). Neither needs the
// daemon.
func Privguard(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "lists" {
		return checkLists(stdout, stderr)
	}
	if len(args) != 2 || args[0] != "scan" {
		fmt.Fprintln(stderr, privguardUsage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	lines, err := scanPublication(ctx, args[1])
	if err != nil {
		fmt.Fprintf(stderr, "foreman privguard scan: %v\n", err)
		return 2
	}
	if len(lines) == 0 {
		fmt.Fprintln(stdout, "隐私扫描通过：工作树与全部提交都没有命中，可以首次发布")
		return 0
	}
	for _, l := range lines {
		fmt.Fprintf(stdout, "命中：%s\n", l)
	}
	fmt.Fprintf(stdout, "共 %d 处命中，禁止首次发布；历史里的值要改写提交才能清除，工作树里删除不够\n", len(lines))
	return 1
}

// scanPublication scans dir with the owner's global terms list and the terms
// list of the project whose repo_path is dir, and returns one line per distinct
// finding. The global list must exist and hold a term: a scan without the
// owner's terms must not say "clean".
func scanPublication(ctx context.Context, dir string) ([]string, error) {
	home, err := clicore.ForemanHome()
	if err != nil {
		return nil, err
	}
	global := app.TermsPath(home)
	if st := privguard.StateOfTerms(global); st != privguard.TermsFilled {
		return nil, fmt.Errorf("the owner's sensitive-terms list is missing, unreadable or empty (%s)", filepath.Join(schema.Dir, schema.TermsFile))
	}
	paths := []string{global}
	eff, err := schema.Load(home)
	if err != nil {
		return nil, err
	}
	want := realPath(dir)
	var approved []privguard.ApprovedImage
	for name, p := range eff.Projects {
		if p.RepoPath != "" && realPath(p.RepoPath) == want {
			paths = append(paths, app.ProjectTermsPath(home, name))
			approved = append(approved, stages.ApprovedImages(p)...)
		}
	}
	terms, err := leaks.LoadTerms(paths...)
	if err != nil {
		return nil, err
	}
	var found []privguard.Finding
	err = leaks.Safely(func() (failed error) {
		found, failed = privguard.ScanPublication(ctx, dir, terms, approved...)
		return failed
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var lines []string
	for _, f := range found {
		if l := f.String(); !seen[l] {
			seen[l] = true
			lines = append(lines, l)
		}
	}
	sort.Strings(lines) // commits of equal time come in no fixed order
	lines = append(lines, privguard.OwnerImageNotes(found)...)
	return lines, nil
}

// realPath is p cleaned and with symlinks resolved when it exists.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}
