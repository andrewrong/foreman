package main

import (
	"testing"

	"github.com/andrewrong/foreman/internal/ops/wincap"
)

// Every subcommand is either an ability a window is told about or excluded from
// windows with a reason, so a new one cannot exist without the windows knowing.
// test:window-abilities-cover-commands (D-706)
func TestWindowAbilitiesCoverCommands(t *testing.T) {
	registered := map[string]bool{}
	for _, a := range wincap.Builtin(wincap.Facts{}) {
		for _, c := range a.Commands {
			registered[c] = true
		}
	}
	excluded := wincap.Excluded()
	all := commands()
	for name := range all {
		if registered[name] == (excluded[name] != "") {
			t.Errorf("foreman %s: give it in wincap.Builtin or say in wincap.Excluded why a window has no use for it (exactly one)", name)
		}
	}
	for name := range registered {
		if all[name] == nil {
			t.Errorf("wincap.Builtin names foreman %s, which does not exist", name)
		}
	}
	for name, why := range excluded {
		if all[name] == nil || why == "" {
			t.Errorf("wincap.Excluded has a stale or unexplained entry %s", name)
		}
	}
}
