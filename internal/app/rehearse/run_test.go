package rehearse

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:rehearsal-is-read-only (D-425 3): a rehearsal builds and runs only in
// scratch directories: the source repository is untouched (no new files, same
// HEAD, no build output) and the scratch directories are gone afterwards.
func TestRehearsalIsReadOnly(t *testing.T) {
	repo := gitRepo(t, map[string]string{"a.txt": "x\n", ".privguard/allow.yaml": "reasons: []\n"})
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	before := tree(t, repo)
	s := svc(t, "[services.w]\nway = \"host\"\nrepo = \"o/w\"\nbuild = [\"touch out.bin\"]\nartifacts = [\"out.bin\"]\nrun = [\"./out.bin\"]\n")
	rep := Run(context.Background(), Inputs{Project: "demo", Repo: repo, Branch: "main", L0: []string{"touch scratch.flag"},
		Services: []*services.Service{s["w"]}, All: s, Environ: os.Environ(),
		CIState: func(context.Context) (string, error) { return "green", nil }})
	if !rep.Passed() {
		t.Fatalf("rehearsal should pass:\n%s", rep.Text())
	}
	if after := tree(t, repo); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("source repository changed: %v -> %v", before, after)
	}
	left, _ := os.ReadDir(tmp)
	for _, e := range left {
		if strings.HasPrefix(e.Name(), "rehearse-") {
			t.Fatalf("scratch directory left behind: %s", e.Name())
		}
	}
}

func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !strings.Contains(p, "/.git/") && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}
