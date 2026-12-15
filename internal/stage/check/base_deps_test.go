package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

func baseOf(t *testing.T, w *world, home, project string, lang string, ov map[string]model.ProfileOverride) model.LangBase {
	t.Helper()
	head, err := w.git.Line(context.Background(), w.sess.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if d, err := HealthRunDir(home, project, lang); err == nil {
			os.RemoveAll(d)
		}
	})
	req := BaseRequest{Head: head, Home: home, Project: project, Override: ov,
		Mise: map[string]bool{"go": true, "node": true, "uv": true}}
	for _, p := range testProfiles() {
		if p.Lang == lang {
			req.Profile = p
		} else {
			req.Others = append(req.Others, p)
		}
	}
	return BaseLang(context.Background(), w.env, req)
}

// test:base-lang-prepares-other-language-roots (task 375, D-343): the go base
// run of a project whose go L0 builds a typescript root (pairfob's
// scripts/embed-pwa.sh runs vite in pwa) finds that root's installed
// dependencies: the base run of one language prepares the other languages'
// roots first, and runs none of their checks.
func TestBaseLangPreparesOtherLanguageRoots(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	home := longHome(t, 40)
	own := [][]string{{"sh", "-c", "echo go-own-ran"}}
	got := baseOf(t, w, home, "deps", "go", map[string]model.ProfileOverride{"go": {L0: &own}})
	if !got.OK {
		t.Fatalf("base run: %+v", got)
	}
	dir, _ := HealthRunDir(home, "deps", "go")
	b := testkit.ReadFile(t, filepath.Join(dir, L0LogFile))
	log := b
	mustHave(t, log, "ts-prepare dir=web", "go-own-ran")
	if strings.Index(log, "ts-prepare") > strings.Index(log, "go-own-ran") {
		t.Errorf("the go command ran before the typescript prepare:\n%s", log)
	}
	mustNot(t, log, "ts-tsc", "ts-vitest", "py-")
}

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

// test:base-lang-failure-carries-exit-and-output (task 375, D-350): a failing
// L0 command of a base run reaches the OB-13 line with its exit code and the
// tail of its output, not only its argv.
func TestBaseLangFailureCarriesExitAndOutput(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	home := longHome(t, 40)
	got := baseOf(t, w, home, "tail", "python", wideOverride([]string{"sh", "-c", "echo vite-not-found-line; c=3; exit $c"}))
	if got.OK || !strings.Contains(got.Detail, "exit 3") || !strings.Contains(got.Detail, "vite-not-found-line") {
		t.Errorf("detail %q, want the exit code and the output", got.Detail)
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
	home := longHome(t, 40)
	got := baseOf(t, w, home, "tc", "python", wideOverride([]string{"sh", "-c", `test "$GOTOOLCHAIN" = local || { echo "GOTOOLCHAIN=$GOTOOLCHAIN"; exit 1; }`}))
	if !got.OK {
		t.Errorf("base run: %+v", got)
	}
}
