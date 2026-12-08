package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:l0-project-wide-prepares-untouched-roots (D-343): a step that touches no
// language root still gets the prepare of every root that has one when the
// project has project-wide L0 steps, before those steps run (R-pi-agent-lab-8:
// the project-wide check:secrets ran without `npm install` and could not find
// tsx). The root's own commands stay skipped; without project-wide steps
// nothing is prepared.
func TestL0ProjectWidePreparesUntouchedRoots(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	wide := []string{"sh", "-c", "echo project-wide-ran"}
	ev, log := runWide(t, w, wideOverride(wide), map[string]string{"README.md": "docs only\n"})
	if ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v\n%s", ev, log)
	}
	mustHave(t, log, "# l0 typescript web: untouched", "ts-prepare dir=web", "project-wide-ran")
	if strings.Index(log, "ts-prepare dir=web") > strings.Index(log, "project-wide-ran") {
		t.Errorf("project-wide step ran before the prepare:\n%s", log)
	}
	for _, not := range []string{"ts-tsc", "ts-eslint", "ts-vitest", "py-", "go-l0"} {
		if strings.Contains(log, not) {
			t.Errorf("untouched root ran %q:\n%s", not, log)
		}
	}

	w2 := newWorldSeeded(t, nil, seedMultiLang())
	ev, log = runWide(t, w2, nil, map[string]string{"README.md": "docs only\n"})
	if ev.Name != model.EventCheckPass || strings.Contains(log, "ts-prepare") {
		t.Errorf("event %+v: no project-wide step, yet an untouched root was prepared:\n%s", ev, log)
	}
}

// test:l0-project-wide-prepares-untouched-roots-in-script (D-343): the same plan
// through the L0 script a session runs (D-222).
func TestL0ProjectWidePreparesUntouchedRootsInScript(t *testing.T) {
	repo, _ := scriptRepo(t, seedMultiLang(), map[string]string{"README.md": "docs only\n"})
	wide := [][]string{{"sh", "-c", "echo project-wide-ran"}}
	out, code, _ := runScript(t, repo, ScriptRequest{
		Profiles: testProfiles(),
		Override: map[string]model.ProfileOverride{model.ProjectWide: {L0: &wide}},
	})
	if code != 0 || !strings.Contains(out, "ts-prepare") || strings.Contains(out, "ts-tsc") {
		t.Errorf("exit %d, want the prepare and no root command:\n%s", code, out)
	}
}

// test:l0-module-not-found-is-environment (D-343): a Node or Python
// missing-module failure is environment-class (D-105): the stage reports an
// infra event with the environment prefix and the issue the stage's route
// records, not a check failure that would cost a repair round.
func TestL0ModuleNotFoundIsEnvironment(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"node":   "Error [ERR_MODULE_NOT_FOUND]: Cannot find package 'tsx' imported from /w/scripts/check.ts",
		"python": "ModuleNotFoundError: No module named 'yaml'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, fr := brokenBase(t)
			w.commit(map[string]string{"extra.go": "package sum\n"})
			r := w.req()
			r.Commands = [][]string{{"sh", "-c", "echo \"" + line + "\"; exit 1"}}
			ev, err := Run(context.Background(), w.env, r)
			if err != nil || ev.Name != model.EventInfra || !strings.HasPrefix(ev.Detail, EnvDetailPrefix) {
				t.Fatalf("event %+v err %v, want an environment infra event", ev, err)
			}
			if len(fr.issues) != 1 || len(fr.main) != 0 {
				t.Errorf("issues %+v main %+v, want one environment issue", fr.issues, fr.main)
			}
		})
	}
}
