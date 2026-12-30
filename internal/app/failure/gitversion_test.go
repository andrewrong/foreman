package failure

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// fakeGit is a git in a new directory that only reports version.
func fakeGit(t *testing.T, version string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "git")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'git version "+version+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// D-701: the diffs foreman reads need git >= 2.41 (--attr-source). The daemon's
// git and the first git on the sandbox PATH are checked; a too old one is a
// failed check naming binary, version and need, and one open note for the owner
// however often the daemon restarts.
func TestStartupChecksGitVersion(t *testing.T) {
	old, cur := fakeGit(t, "2.39.5 (Apple Git-154)"), fakeGit(t, "2.41.0")
	for _, c := range []struct {
		name, daemon, sandbox string
		bad                   []string
	}{
		{"both new", cur, cur, nil},
		{"daemon old", old, cur, []string{"git-version"}},
		{"sandbox old", cur, old, []string{"git-version-sandbox"}},
		{"daemon missing", cur + "-none", cur, []string{"git-version"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, clk := context.Background(), clock.NewFake(time.Unix(1_800_000_000, 0))
			st, err := sqlite.Open(ctx, t.TempDir(), clk)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			g := GitVersions{Work: st.Work, Clock: clk}
			path := filepath.Join(t.TempDir(), "empty") + string(os.PathListSeparator) + filepath.Dir(c.sandbox)
			g.Check(ctx, c.daemon, path) // the daemon restarts
			var bad, texts []string
			for _, ck := range g.Check(ctx, c.daemon, path) {
				if ck.OK {
					continue
				}
				bad, texts = append(bad, ck.Name), append(texts, ck.Detail)
				if !strings.Contains(ck.Detail, "2.41") || (c.name != "daemon missing" && (!strings.Contains(ck.Detail, old) || !strings.Contains(ck.Detail, "2.39.5"))) {
					t.Errorf("detail lacks the binary, its version or the need: %s", ck.Detail)
				}
			}
			if strings.Join(bad, ",") != strings.Join(c.bad, ",") {
				t.Errorf("failed checks %v, want %v", bad, c.bad)
			}
			notes, err := note.Store{DB: st.Work, Clock: clk}.Open(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(notes) != len(texts) || (len(notes) == 1 && notes[0].Text != texts[0]) {
				t.Errorf("owner notes %+v, want %q", notes, texts)
			}
		})
	}
}
