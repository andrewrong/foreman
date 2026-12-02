package loop

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
)

// test:projects-share-the-session-slots (D-211): one daemon serves projects p
// and q on a single session slot with equal shares. p has many ready
// requirements with the lower numbers, q has one. By D-189 alone p would take
// every slot first; with the share, q's session starts among the first two.
func TestProjectsShareTheSessionSlots(t *testing.T) {
	t.Parallel()
	other := NewFixture(t) // q's remote
	seed := func(t *testing.T, a *app.App, clk clock.Clock) {
		for i := 1; i <= 4; i++ {
			SeedReq(t, a, clk, fmt.Sprintf("R-p-%d", i))
		}
		SeedReq(t, a, clk, "R-q-10")
	}
	s := NewScenarioTuned(t, seed, func(c *app.Config) {
		c.Workers = 1
		SeedWarmCache(t, c.Home, "q", other.RemoteSHA("refs/heads/main"))
		c.More = []app.ProjectConfig{{Name: "q", Remote: other.Remote, Repo: c.Repo, L0: c.L0}}
	})
	var started []string
	for i := 0; i < 8 && len(started) < 2; i++ {
		s.Tick()
		started = sessionOrder(t, s)
	}
	if len(started) < 2 {
		t.Fatalf("only %v started after 8 ticks", started)
	}
	if !strings.Contains(strings.Join(started[:2], " "), "R-q-10") {
		t.Errorf("the first two sessions went to %v, want one for project q (equal share)", started[:2])
	}
}

// test:p0-preempts-project-share (D-211): a P0 requirement of project q goes
// before project p's sessions although p has the lower numbers.
func TestP0PreemptsProjectShare(t *testing.T) {
	t.Parallel()
	other := NewFixture(t)
	seed := func(t *testing.T, a *app.App, clk clock.Clock) {
		for i := 1; i <= 3; i++ {
			SeedReq(t, a, clk, fmt.Sprintf("R-p-%d", i))
		}
		SeedReq(t, a, clk, "R-q-10")
		err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE requirements SET priority = 'P0' WHERE id = 'R-q-10'`)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	s := NewScenarioTuned(t, seed, func(c *app.Config) {
		c.Workers = 1
		SeedWarmCache(t, c.Home, "q", other.RemoteSHA("refs/heads/main"))
		c.More = []app.ProjectConfig{{Name: "q", Remote: other.Remote, Repo: c.Repo, L0: c.L0}}
	})
	var started []string
	for i := 0; i < 8 && len(started) < 1; i++ {
		s.Tick()
		started = sessionOrder(t, s)
	}
	if len(started) == 0 || !strings.HasPrefix(started[0], "R-q-10/") {
		t.Errorf("first session went to %v, want the P0 requirement R-q-10", started)
	}
}

// sessionOrder lists the steps of the Runs started so far, oldest first.
func sessionOrder(t *testing.T, s *Scenario) []string {
	t.Helper()
	var out []string
	err := s.App.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT step_id FROM runs WHERE role IN ('coder', 'reviewer') ORDER BY started_at, LENGTH(id), id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
