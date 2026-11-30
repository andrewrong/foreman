package lint

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dirTree reads a directory as a Tree (the .git directory is skipped).
func dirTree(t *testing.T, root string) Tree {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return Tree{Files: files, Read: func(p string) (string, error) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		return string(b), err
	}}
}

// TestDocDriftRepoClean: the design files and docs/dev/plan.md of this
// repository name no missing path and no superseded decision (D-143).
func TestDocDriftRepoClean(t *testing.T) {
	for _, m := range DocDrift(dirTree(t, "../../..")) {
		t.Error(m)
	}
}

func driftFixture(t *testing.T, files map[string]string) []string {
	t.Helper()
	return DocDrift(dirTree(t, writeSpec(t, files)))
}

func TestDocDriftFindsMissingPaths(t *testing.T) {
	got := driftFixture(t, map[string]string{
		"internal/real/a.go":       "package real",
		"spec/design/modules.yaml": "planned:\n  - { package: internal/future, by: x }\n",
		"spec/design/x.yaml":       "duty: \"see internal/real/a.go, internal/real and internal/gone/b.go.\"\nmore: internal/future/c.go\nglob: internal/*/a.go internal/<m>/a.go\nskip: internal/other/z.go # docpath:ignore\n",
		"spec/decisions.yaml":      "decisions: []\n",
		"docs/dev/plan.md":         "uses `internal/real/a.go` and internal/moved/\n",
	})
	want := []string{
		"docs/dev/plan.md:1: cited path internal/moved does not exist",
		"spec/design/x.yaml:1: cited path internal/gone/b.go does not exist",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestDocDriftFindsSupersededRefs(t *testing.T) {
	got := driftFixture(t, map[string]string{
		"spec/decisions.yaml": "decisions:\n  - {id: D-001, status: superseded}\n  - {id: D-002, status: active}\n",
		"docs/dev/plan.md":    "ok D-002\nold D-001 and D-002\n",
	})
	if len(got) != 1 || !strings.Contains(got[0], "plan.md:2") || !strings.Contains(got[0], "D-001") {
		t.Fatalf("got %q, want one finding for D-001 on line 2", got)
	}
}
