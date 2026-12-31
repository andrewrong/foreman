package app

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app/failure"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// D-104 ① (task 328): a project that is always due but whose check cannot be
// made must not starve the projects after it; the tick moves on to the next
// due project and runs its check.
func TestHealthTickSkipsUnmakeableCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newHealthRig(t)
	r.app.Projects[0].health.Run = func(context.Context, string) (stagecheck.Health, error) {
		return stagecheck.Health{}, errors.New("toolchain go@1.26.10 not installed")
	}
	var bRuns []string
	hb := &failure.Health{DB: r.stores.Global, Clock: r.clk, Project: "b", Config: "cfg-1", Enabled: true,
		Head: func(context.Context) (string, bool, error) { return "b2b2b2b2b2b2b2b2", true, nil },
		Run: func(_ context.Context, sha string) (stagecheck.Health, error) {
			bRuns = append(bRuns, sha)
			return stagecheck.Health{OK: true, Head: sha}, nil
		}}
	if err := hb.Load(ctx); err != nil {
		t.Fatal(err)
	}
	r.app.Projects[1].health = hb

	var out bytes.Buffer
	if !r.app.HealthTick(ctx, &out) {
		t.Fatalf("tick made no check; log: %s", out.String())
	}
	if len(bRuns) != 1 || bRuns[0] != "b2b2b2b2b2b2b2b2" {
		t.Errorf("project b runs %q, want its head checked in the same tick", bRuns)
	}
	if rec := hb.Last(); rec == nil || rec.Head != "b2b2b2b2b2b2b2b2" || !rec.OK {
		t.Errorf("project b record %+v ok=%v, want a passing record at its head", rec, rec != nil)
	}
	if !strings.Contains(out.String(), "health a: check of") || !strings.Contains(out.String(), "health b: ok") {
		t.Errorf("log %q, want a's not-made line and b's ok line", out.String())
	}
}
