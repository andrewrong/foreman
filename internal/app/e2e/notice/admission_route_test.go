package notice

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestAdmissionGapGoesToMainWindowOnce: an admission item only configuration
// can settle (S3: CI checks without a local L0 row) is left as a note for the
// development window, not pushed to the owner, and a daemon restarted over the
// same data does not leave it again (D-414).
func TestAdmissionGapGoesToMainWindowOnce(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, NoSeed, func(cfg *app.Config) { // a Go profile makes the admission standard run
		cfg.Profiles = []model.Profile{{Lang: "go", Markers: []string{"go.mod"}, Exts: []string{".go"}, Tools: []string{"go"}, L0: [][]string{{"go", "test", "./..."}}}}
		cfg.CILive = func(string) schema.Project { return schema.Project{} } // no [[ci]] rows
	})
	s.Gh.Set(func() { s.Gh.Workflows = map[string]string{"ci.yml": CIWorkflow} })
	restart := func() { // a new daemon process on the same home and the same fake GitHub
		if err := s.App.Close(); err != nil {
			t.Fatal(err)
		}
		a, err := app.Compose(t.Context(), s.Cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		s.App = a
	}
	chat := &CIChat{} // the owner's channel; the old code pushed admission gaps through it
	notes := func() []string {
		var out []string
		err := s.App.Stores.Work.Read(t.Context(), func(tx *sql.Tx) error {
			rows, err := tx.Query(`SELECT text FROM main_notes ORDER BY id`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var text string
				if err := rows.Scan(&text); err != nil {
					return err
				}
				out = append(out, text)
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	restart() // the new daemon checks onboarding with the gap present
	got := notes()
	var found string
	for _, n := range got {
		if strings.Contains(n, "接入标准") {
			found = n
		}
	}
	if found == "" {
		t.Fatalf("no main-window note about the admission gap: %q", got)
	}
	for _, want := range []string{"项目 p", "S3", "owner 没有被推送"} {
		if !strings.Contains(found, want) {
			t.Errorf("note lacks %q:\n%s", want, found)
		}
	}
	before := len(got)
	restart()
	if after := notes(); len(after) != before {
		t.Errorf("a restart left the same admission note again: %d -> %d notes", before, len(after))
	}
	// Compose runs its first check before the owner's channel exists, so a push
	// there would be dropped for the wrong reason. Wire the channel, then let the
	// gap change (a second uncovered job) and check again: the new set is told to
	// the main window and still not to the owner.
	s.App.SetCIKitNotify(chat.Send, nil)
	s.Gh.Set(func() { s.Gh.Workflows["ci.yml"] += docsJob })
	s.App.CheckOnboarding(t.Context())
	if after := notes(); len(after) != before+1 || !strings.Contains(after[len(after)-1], "接入标准") {
		t.Fatalf("a changed gap did not leave a new note: %d -> %q", before, after)
	}
	if got := chat.All(); len(got) != 0 || chat.Attempts() != 0 {
		t.Errorf("the owner was pushed an admission gap: %q", got)
	}
}
