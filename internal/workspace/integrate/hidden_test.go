package integrate

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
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

// The reviewer's diff shows text whatever the repository's attributes and diff
// drivers say, names a binary file (decided by its content) with size and blob
// hash instead of printing it, and shows the attribute change itself (D-701).
func TestReviewPacketShowsTextWhateverAttributesSay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHistDir(t)
	p := h.Path
	testkit.Git(t, p, "config", "diff.blank.textconv", "true")
	testkit.Git(t, p, "config", "diff.gone.command", "true")
	base := h.commit(t, "root", map[string]string{"keep.txt": "k\n"})
	head := h.commit(t, "hide", map[string]string{
		".gitattributes": "*.go -diff\n*.sh binary\n*.md diff=blank\n*.py diff=gone\n",
		"a.go":           "package hiddenGo\n",
		"b.sh":           "echo hiddenSh\n",
		"c.md":           "hiddenMd\n",
		"d.py":           "hiddenPy = 1\n",
		"e.bin":          "\x00" + strings.Repeat("hiddenBin\n", 2000),
	})
	blob := testkit.Git(t, p, "rev-parse", head+":e.bin")
	packet := h.ReviewPacket(ctx, base, head, 1<<20)
	for _, want := range []string{"+package hiddenGo", "+echo hiddenSh", "+hiddenMd", "+hiddenPy = 1", "+*.go -diff", "e.bin", "20001 bytes", blob[:7]} {
		if !strings.Contains(packet.Diff, want) {
			t.Errorf("diff lacks %q:\n%s", want, packet.Diff)
		}
	}
	if strings.Contains(packet.Diff, "hiddenBin") {
		t.Errorf("a binary file's content is in the diff")
	}
	// the size cap holds, and the attribute change is what is kept first
	cut := h.ReviewPacket(ctx, base, head, 400)
	if !cut.Truncated || len(cut.Diff) > 400 || !strings.Contains(cut.Diff, "+*.go -diff") {
		t.Errorf("cut packet: truncated %v, %d bytes:\n%s", cut.Truncated, len(cut.Diff), cut.Diff)
	}
}
