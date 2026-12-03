package retry

import (
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

func lifecycleConfig(c *app.Config) {
	c.Run = schema.Run{SilentAfter: schema.Duration(15 * time.Minute), SilentBashGrace: schema.Duration(5 * time.Minute), KeepOKStreams: 20}
}

// test:api-error-rerun-in-the-same-run: a session that ends on an overloaded API error is
// launched again inside the same Run; the Run ends ok, the blueprint spends no infra count, and
// the machine reaches done.
func TestApiErrorRerunInTheSameRun(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, Seed, lifecycleConfig)
	s.Q.Push("coder", scripted.Script{Actions: []scripted.Action{
		{Finish: &scripted.Finish{Turns: 1, IsError: true, Text: `API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}},
	}})
	s.Q.Push("coder", CoderCommits("after the outage", OkFiles()))
	s.Finish()

	coders := s.RunsOf("coder")
	if len(coders) != 1 || coders[0].Outcome != "ok" || s.Bp() != "done" {
		t.Fatalf("coder runs %+v state %s, want one Run that ended ok (the rerun happens inside it)", coders, s.Bp())
	}
	var infra int
	Query(t, s.App, `SELECT COALESCE(json_extract(bp, '$.counters.infra'), 0) FROM requirements WHERE id = '`+ReqID+`'`, &infra)
	if infra != 0 {
		t.Errorf("infra count %d spent on an API error that passed", infra)
	}
}
