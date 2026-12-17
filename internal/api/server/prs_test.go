package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// The PR endpoint answers from the mirror tables only: per project the sync
// state and the PRs newest first, each with the requirement whose branch it is.
func TestApiPrsServedFromMirror(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(ctx, t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	err = st.Work.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO gh_sync (repo, project, last_try_at, last_ok_at, last_full_at, last_error, backoff_until)
 VALUES ('acme/widgets', 'widgets', '2026-12-02T08:55:00Z', '2026-12-02T08:50:00Z', '2026-12-02T08:50:00Z', 'github: 502 bad gateway', ''),
        ('acme/gears', 'gears', '', '', '', '', '')`,
			`INSERT INTO gh_pulls (repo, project, number, title, url, author, state, draft, head_branch, head_sha, base_branch, ci, review, created_at, updated_at, merged_at, closed_at, synced_at) VALUES
 ('acme/widgets', 'widgets', 3, 'Add digest', 'https://github.com/acme/widgets/pull/3', 'bot', 'open', 1, 'foreman/R-widgets-4', 'abc', 'main', 'pending', 'review_required', '2026-12-02T07:00:00Z', '2026-12-02T08:00:00Z', '', '', '2026-12-02T08:50:00Z'),
 ('acme/widgets', 'widgets', 2, 'Fix leak', 'https://github.com/acme/widgets/pull/2', 'dev', 'merged', 0, 'hand/fix', 'def', 'main', 'success', 'approved', '2026-12-01T07:00:00Z', '2026-12-01T09:00:00Z', '2026-12-01T09:00:00Z', '2026-12-01T09:00:00Z', '2026-12-02T08:50:00Z')`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	req := model.Requirement{ID: "R-widgets-4", Kind: model.KindFeature, Source: model.SourceOwner, Priority: "P2", SpecVersion: 1,
		Spec: model.Spec{Title: "Add digest"}, Branch: "foreman/R-widgets-4", Status: model.StatusSubmitted, Size: "s", Flow: model.FlowBlueprint}
	if err := state.InsertRequirement(ctx, st.Work, req); err != nil { // C-01: requirements are written through the state package
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	Source{Work: st.Work, Clock: clk, Home: t.TempDir(), Loc: time.UTC}.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, PRsPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got PRs
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Projects) != 2 || got.Projects[0].Project != "gears" || got.Projects[1].Project != "widgets" {
		t.Fatalf("projects = %+v", got.Projects)
	}
	gears, w := got.Projects[0], got.Projects[1]
	if gears.PRs == nil || len(gears.PRs) != 0 || gears.LastSyncedAt != "" {
		t.Fatalf("a never synced project = %+v, want an empty list and no sync time", gears)
	}
	if w.Repo != "acme/widgets" || w.LastSyncedAt != "2026-12-02T08:50:00Z" || w.SyncError != "github: 502 bad gateway" || len(w.PRs) != 2 {
		t.Fatalf("widgets = %+v", w)
	}
	first, second := w.PRs[0], w.PRs[1]
	if first.Number != 3 || !first.Draft || first.State != "open" || first.CI != "pending" || first.Review != "review_required" ||
		first.ReqID != "R-widgets-4" || first.URL != "https://github.com/acme/widgets/pull/3" || first.HeadBranch != "foreman/R-widgets-4" {
		t.Fatalf("first = %+v", first)
	}
	if second.Number != 2 || second.State != "merged" || second.ReqID != "" || second.MergedAt != "2026-12-01T09:00:00Z" {
		t.Fatalf("second = %+v", second)
	}
}
