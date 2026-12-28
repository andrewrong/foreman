package quota

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// TestStatusShowsRunModels: a blueprint requirement driven through the scripted
// harness records the model id its result event named in runs.usage, and
// foreman status (collected and rendered as the CLI does) shows it (D-586).
func TestStatusShowsRunModels(t *testing.T) {
	t.Parallel()
	f, a, clk := BlueprintWorld(t)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "reviewing", CollectContexts(f, map[string]string{}))
	var models string
	Query(t, a, `SELECT json_extract(usage, '$.models') FROM runs WHERE req_id = 'R-m1' AND role = 'coder' AND status = 'ended' ORDER BY length(id), id LIMIT 1`, &models)
	if models != `["scripted"]` {
		t.Fatalf("coder run usage models %q", models)
	}
	st, err := server.Collect(context.Background(), a.Stores.Work, clk.Now(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	got := client.Render(st, time.UTC)
	if !strings.Contains(got, "实际模型 scripted") {
		t.Errorf("status lacks the run's model:\n%s", got)
	}
}
