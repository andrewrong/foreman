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
	// The record an older daemon kept for its rectification requirement is
	// left alone and does not stop this one from starting (D-681).
	if err := s.App.Stores.Global.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('admission/p', '{"req":"R-p-99","at":"2026-12-01T00:00:00Z"}') ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
		return err
	}); err != nil {
		t.Fatal(err)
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

// test:onboard-unreadable-repo-files-no-rectification (D-633): a token that
// cannot read the repository gets 404 on the workflows; S3 says the PR trigger
// was not checked and asks no session to add one. A readable repository without
// workflows still shows OB-14 in the report and in status. No admission finding
// ever becomes a requirement (D-681).
func TestOnboardUnreadableRepoFilesNoRectification(t *testing.T) {
	t.Parallel()
	const notChecked, missing = "无法读取 .github/workflows，PR 触发未检查", "没有在 PR 上触发的 CI workflow"
	for _, noAccess := range []bool{true, false} {
		s := NewScenarioTuned(t, NoSeed, nil) // no profile yet, so no admission requirement is open
		s.Gh.Set(func() {
			s.Gh.NoAccess = noAccess
			s.Gh.WorkflowFail = 404 // readable or not, the directory answers 404
		})
		if err := s.App.Close(); err != nil {
			t.Fatal(err)
		}
		s.Cfg.Profiles = []model.Profile{{Lang: "go", Markers: []string{"go.mod"}, Exts: []string{".go"}, Tools: []string{"go"}, L0: [][]string{{"go", "test", "./..."}}}}
		a, err := app.Compose(t.Context(), s.Cfg) // a profile makes the admission standard run
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		s.App = a
		report, err := s.App.OnboardCommand(t.Context(), "p")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(report, notChecked); got != noAccess {
			t.Errorf("noAccess %v: report says not checked = %v:\n%s", noAccess, got, report)
		}
		if got := strings.Contains(report, missing); got == noAccess {
			t.Errorf("noAccess %v: report has OB-14 = %v:\n%s", noAccess, got, report)
		}
		if got := strings.Contains(strings.Join(s.App.OnboardLines(), "\n"), missing); got == noAccess {
			t.Errorf("noAccess %v: status has OB-14 = %v: %q", noAccess, got, s.App.OnboardLines())
		}
		var n int
		err = s.App.Stores.Work.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT COUNT(*) FROM requirements`).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("noAccess %v: the onboarding check made %d requirements, want none", noAccess, n)
		}
	}
}
