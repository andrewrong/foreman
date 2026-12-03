package integrate

import (
	"context"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// MigrationClash is a migration number used by more than one file of the same
// directory: Added is the file the requirement branch brought, Others the
// files that already had the number.
type MigrationClash struct {
	Number string
	Added  string
	Others []string
}

var migrationNumber = regexp.MustCompile(`^(\d+)`)

// DuplicateMigrations lists the numbered files the requirement branch added
// under dirs (repo-relative directories, e.g. "migrations/") whose number is
// already used by another file of that directory in the branch tip (D-235).
// It is meant for the tip right after the default branch was merged into the
// branch: two requirements that each took the next number then meet here. A
// number counts by value, so 0077 and 77 are the same. Files that clash
// without the branch having added one are not reported (they were already on
// the default branch).
func (d *Dir) DuplicateMigrations(ctx context.Context, reqID string, dirs []string) ([]MigrationClash, error) {
	if len(dirs) == 0 {
		return nil, nil
	}
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return nil, err
	}
	tip := "refs/heads/" + branch
	base, err := d.r.Line(ctx, d.Path, "merge-base", d.mirrorBase(), tip)
	if err != nil {
		return nil, err
	}
	added, err := d.r.Run(ctx, d.Path, "diff", "--name-only", "--diff-filter=A", "-z", base, tip)
	if err != nil {
		return nil, err
	}
	var out []MigrationClash
	for _, f := range strings.Split(added, "\x00") {
		dir, num, ok := migrationFile(f, dirs)
		if !ok {
			continue
		}
		listing, err := d.r.Run(ctx, d.Path, "ls-tree", "--name-only", "-z", tip, dir+"/")
		if err != nil {
			return nil, err
		}
		var others []string
		for _, o := range strings.Split(listing, "\x00") {
			if _, n, ok := migrationFile(o, []string{dir}); ok && n == num && o != f {
				others = append(others, o)
			}
		}
		if len(others) > 0 {
			sort.Strings(others)
			out = append(out, MigrationClash{Number: num, Added: f, Others: others})
		}
	}
	return out, nil
}

// migrationFile reports the directory (no trailing slash) and the number
// (leading zeros dropped) of a file directly inside one of dirs whose name
// starts with digits.
func migrationFile(file string, dirs []string) (dir, num string, ok bool) {
	file = strings.TrimSpace(file)
	for _, d := range dirs {
		d = strings.TrimSuffix(path.Clean(d), "/")
		if path.Dir(file) != d {
			continue
		}
		m := migrationNumber.FindString(path.Base(file))
		if m == "" {
			return "", "", false
		}
		if num = strings.TrimLeft(m, "0"); num == "" {
			num = "0"
		}
		return d, num, true
	}
	return "", "", false
}
