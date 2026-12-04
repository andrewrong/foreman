package lifecycle

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestRunNoteInfraFallsBackToDetail: an infra-outcome event that carries only a
// Detail (a killed L0 command, a timeout, a passed bound) still leaves a reason
// in the run note: its kind and the detail, redacted and bounded (D-277).
func TestRunNoteInfraFallsBackToDetail(t *testing.T) {
	t.Parallel()
	got := RunNote(model.Event{Name: model.EventInfra, Detail: `L0 command "go test" was killed`})
	if got != `other: L0 command "go test" was killed` {
		t.Errorf("infra note %q", got)
	}
	if got := RunNote(model.Event{Name: model.EventDeadlinePassed, Detail: "no run found"}); got != "timeout: no run found" {
		t.Errorf("deadline note %q", got)
	}
	if got := RunNote(model.Event{Name: model.EventInfra, Detail: "x", Note: "own note | stderr tail: boom"}); got != "other: own note | stderr tail: boom" {
		t.Errorf("an event with its own note lost it: %q", got)
	}
	long := RunNote(model.Event{Name: model.EventInfra, Detail: strings.Repeat("é", 9000)})
	if len(long) > 5000 || !strings.HasPrefix(long, "other: é") {
		t.Errorf("long note length %d, want bounded and valid UTF-8", len(long))
	}
	body := "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a"
	secret := RunNote(model.Event{Name: model.EventInfra, Detail: "failed with token " + "ghp" + "_" + body}) // built at run time so no scan sees a token literal
	if strings.Contains(secret, body) {
		t.Errorf("note kept a token: %q", secret)
	}
	if got := RunNote(model.Event{Name: model.EventCheckFail, Detail: "d"}); got != "" {
		t.Errorf("a non-infra event gained a note: %q", got)
	}
}

// TestInfraKindClassesEveryCause: each cause seen in the run history gets its
// own kind, and max_turns is not taken for a crash although both exit non-zero
// (D-277).
func TestInfraKindClassesEveryCause(t *testing.T) {
	t.Parallel()
	infra := func(detail, note string) model.Event {
		return model.Event{Name: model.EventInfra, Detail: detail, Note: note}
	}
	cases := []struct {
		name string
		ev   model.Event
		want string
	}{
		{"quota", infra("session exited with code 1 (quota)", "session exited with code 1 | stderr tail: 429"), "quota"},
		{"transcript", infra("resume failed: no conversation found", ""), "transcript_lost"},
		{"max turns", infra("session exited with code 1", "session exited with code 1 | stdout end: Reached maximum number of turns (60)"), "max_turns"},
		{"l0 timeout", infra(`L0 command "go" timed out after 2m0s (l0_budget.timeout)`, ""), "l0_timeout"},
		{"toolchain", infra("session exited with code 127", "stderr tail: mise: command not found"), "toolchain_missing"},
		{"timeout", infra("session timed out", ""), "timeout"},
		{"deadline", model.Event{Name: model.EventDeadlinePassed, Detail: "wait bound passed"}, "timeout"},
		{"crash", infra("session exited with code 1", "session exited with code 1 | stderr tail: panic"), "crash"},
		{"other", infra("handler said no", ""), "other"},
	}
	for _, c := range cases {
		if got := InfraKind(c.ev); got != c.want {
			t.Errorf("%s: kind %q, want %q", c.name, got, c.want)
		}
		if note := RunNote(c.ev); !strings.HasPrefix(note, c.want+": ") {
			t.Errorf("%s: note %q, want the kind first", c.name, note)
		}
	}
}
