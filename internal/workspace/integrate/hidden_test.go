package integrate

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// Every reader of a gate sees a submodule pointer move and both ends of a
// rename, whatever the repository's own .gitmodules or git config says.
func TestReadersSeeThroughRepositorySettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHistDir(t)
	p := h.Path
	h.commit(t, "root", map[string]string{"old.txt": "one\ntwo\nthree\n", ".gitmodules": "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n"})
	testkit.Mkdir(t, filepath.Join(p, "sub"))
	testkit.Git(t, p, "config", "diff.ignoreSubmodules", "all")
	testkit.Git(t, p, "update-index", "--add", "--cacheinfo", "160000,"+testkit.Git(t, p, "rev-parse", "HEAD")+",sub")
	testkit.Git(t, p, "commit", "-q", "-m", "link")
	base := testkit.Git(t, p, "rev-parse", "HEAD")
	testkit.Git(t, p, "update-index", "--cacheinfo", "160000,"+base+",sub")
	testkit.Git(t, p, "mv", "old.txt", "new.txt")
	testkit.Git(t, p, "commit", "-q", "-m", "move both")
	head := testkit.Git(t, p, "rev-parse", "HEAD")
	want := []string{"new.txt", "old.txt", "sub"}

	got, err := h.FilesBetween(ctx, base, head)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("FilesBetween = %q, %v; want %q", got, err, want)
	}
	commits, err := h.CommitsBetween(ctx, base, head)
	var names []string
	for _, c := range commits {
		for _, f := range c.Files {
			names = append(names, f.Path)
		}
	}
	if slices.Sort(names); err != nil || !slices.Equal(names, want) {
		t.Errorf("CommitsBetween files = %q, %v; want %q", names, err, want)
	}
	packet := h.ReviewPacket(ctx, base, head, 1<<20)
	if slices.Sort(packet.Files); !slices.Equal(packet.Files, want) {
		t.Errorf("ReviewPacket files = %q; want %q", packet.Files, want)
	}
}
