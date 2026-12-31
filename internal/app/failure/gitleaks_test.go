package failure

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:startup-checks-gitleaks (D-704): the status line says whether the gate
// can run the pinned gitleaks, from PATH or an installed mise copy, before a
// requirement fails on it; a machine without it is also one note.
func TestStartupChecksGitleaks(t *testing.T) {
	dir := t.TempDir()
	fake := func(path, say string) {
		testkit.WriteFileMode(t, filepath.Join(dir, path), "#!/bin/sh\necho '"+say+"'\n", 0o700)
	}
	fake("right/gitleaks", "8.30.1")
	fake("old/gitleaks", "8.18.0")
	fake("mise/mise", filepath.Join(dir, "right"))
	for _, c := range []struct {
		name, path string
		ok         bool
		detail     string
	}{
		{"on PATH", "right", true, filepath.Join("right", "gitleaks")},
		{"installed by mise", "mise", true, filepath.Join("right", "gitleaks")},
		{"wrong version", "old", false, "mise install gitleaks@8.30.1"},
		{"missing", "none", false, "mise install gitleaks@8.30.1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("PATH", filepath.Join(dir, c.path))
			ctx, clk := context.Background(), clock.NewFake(time.Unix(1_800_000_000, 0))
			st, err := sqlite.Open(ctx, t.TempDir(), clk)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			g := Gitleaks{Work: st.Work, Clock: clk}
			g.Check(ctx) // the daemon restarts
			got := g.Check(ctx)
			if got.Name != "gitleaks" || got.OK != c.ok || !strings.Contains(got.Detail, c.detail) {
				t.Errorf("check = %+v", got)
			}
			notes, err := note.Store{DB: st.Work, Clock: clk}.Open(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 0, false: 1}[c.ok]; len(notes) != want {
				t.Errorf("notes = %v, want %d", notes, want)
			}
		})
	}
}
