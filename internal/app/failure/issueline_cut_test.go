package failure

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// D-539: the ask a failed CI job opens, as the technical-hold issue entry
// keeps it (recordDevHolds passes the ask's text to LogLines), still has the
// header and the failing part, and says the text was cut.
func TestIssueLineKeepsFailingPart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	req := model.Requirement{ID: "R-a-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/R-a-1", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"}}}
	if err := state.InsertRequirement(ctx, stores.Work, req); err != nil {
		t.Fatal(err)
	}
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.Checking, "foreman/R-a-1", 2
	b, _ := json.Marshal(m)
	if err := stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET bp = ? WHERE id = 'R-a-1'`, string(b))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	lines := []string{"== ci.yml#web"}
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("(pass) case %02d [0.10ms]", i))
	}
	lines = append(lines, "(fail) mounts the app [1.20ms]", "error: missing #app", "##[error]Process completed with exit code 1.")
	for i := 0; i < 20; i++ {
		lines = append(lines, fmt.Sprintf("Post job cleanup step %02d", i))
	}
	bp := &lifecycle.Blueprint{DB: stores.Work, Clock: clk, Head: func(context.Context, string) (string, error) { return "h1", nil }}
	if _, err := bp.Apply(ctx, "R-a-1", blueprint.Event{Name: "check_fail", Signature: "s", Head: "h1", LogTail: strings.Join(lines, "\n")}); err != nil {
		t.Fatal(err)
	}
	var what string
	if err := stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT what FROM asks WHERE req_id = 'R-a-1' ORDER BY id DESC LIMIT 1`).Scan(&what)
	}); err != nil {
		t.Fatal(err)
	}
	log := strings.Join(LogLines(what), "\n")
	for _, want := range []string{"== ci.yml#web", "error: missing #app", faillog.CutNote} {
		if !strings.Contains(log, want) {
			t.Errorf("issue log lacks %q:\n%s", want, log)
		}
	}
}
