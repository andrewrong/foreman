package code

import (
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// test:coder-objection-becomes-event (D-249): a coder result with status
// objection is the coder_objection event carrying the coder's note as it wrote it.
func TestCoderObjectionBecomesEvent(t *testing.T) {
	ev := EventOf(ctxmd.Result{Parsed: &api.Result{Status: "objection", Note: "TestSum expects 4 for Sum(1, 2)"}})
	if ev.Name != model.EventCoderObjection || ev.Detail != "TestSum expects 4 for Sum(1, 2)" {
		t.Fatalf("event %s (%s)", ev.Name, ev.Detail)
	}
}
