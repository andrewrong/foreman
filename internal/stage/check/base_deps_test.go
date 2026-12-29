package check

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:l0-prepares-before-any-root-command (task 375, D-343): in a step that
// changes go only, the prepare of the untouched typescript root runs before the
// go root's own commands, not after them.
func TestL0PreparesBeforeAnyRootCommand(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	own := [][]string{{"sh", "-c", "echo go-own-ran"}}
	ov := wideOverride([]string{"sh", "-c", "echo project-wide-ran"})
	ov["go"] = model.ProfileOverride{L0: &own}
	ev, log := runWide(t, w, ov, map[string]string{"pa/a.go": "package pa\n\nfunc A() int { return 2 }\n"})
	if ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v\n%s", ev, log)
	}
	mustHave(t, log, "ts-prepare dir=web", "go-own-ran")
	if strings.Index(log, "ts-prepare") > strings.Index(log, "go-own-ran") {
		t.Errorf("the go command ran before the typescript prepare:\n%s", log)
	}
}

// test:l0-never-switches-go-toolchain (task 375): L0 commands run with
// GOTOOLCHAIN=local, so a go.mod that asks for a newer go than mise's makes go
// fail at once with a plain message instead of trying to download a toolchain
// into the read-only module cache ("operation not permitted", pairfob typescript
// base run, where `go version` is a [[ci]] step).
func TestL0NeverSwitchesGoToolchain(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	ov := wideOverride([]string{"sh", "-c", `test "$GOTOOLCHAIN" = local || { echo "GOTOOLCHAIN=$GOTOOLCHAIN"; exit 1; }`})
	ev, log := runWide(t, w, ov, map[string]string{"pa/a.go": "package pa\n\nfunc A() int { return 2 }\n"})
	if ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v\n%s", ev, log)
	}
}
