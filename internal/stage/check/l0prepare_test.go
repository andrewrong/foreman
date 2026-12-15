package check

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// tsOnlyEslint is the typescript profile of a root whose only command is the
// optional eslint, so a package.json that does not declare eslint skips every
// command of the root (pairfob's workers root, D-350).
func tsOnlyEslint(prepare []string) []model.Profile {
	say := func(tag string, args ...string) []string {
		return append([]string{"sh", "-c", `echo "` + tag + ` dir=$(basename "$PWD") args=$*"`, "sh"}, args...)
	}
	return []model.Profile{{Lang: "typescript", Markers: []string{"package.json"}, Exts: []string{".ts"},
		Tools: []string{"node"}, Prepare: [][]string{prepare},
		L0:            [][]string{say("ts-eslint", "{pm}", "eslint", "{files}")},
		OptionalTools: map[string]string{"eslint": "package.json"}}}
}

func skippedRootSeed() map[string]string {
	return map[string]string{
		"web/package.json": `{"packageManager": "pnpm@9.1.0"}`,
		"web/src/a.ts":     "export const a = 1\n",
		"mise.toml":        "[tools]\nnode = \"22\"\n",
	}
}

func runProfiles(t *testing.T, w *world, profs []model.Profile, ov map[string]model.ProfileOverride) (model.Event, string) {
	t.Helper()
	w.writeFiles(map[string]string{"web/src/a.ts": "export const a = 2\n"})
	r := w.req()
	r.Commands, r.Profiles, r.Override = nil, profs, ov
	ev, err := Run(context.Background(), w.env, r)
	if err != nil {
		t.Fatal(err)
	}
	b := testkit.ReadFile(t, filepath.Join(r.RunDir, L0LogFile))
	return ev, b
}

// test:l0-project-wide-prepares-skipped-roots (D-350): a root the step touched
// whose every command is skipped (package.json declares no eslint) still gets
// its prepare when project-wide steps follow, before them; the same when the
// project switched the root's commands off. Without project-wide steps, or when
// the tool gate skips the root, nothing is prepared.
func TestL0ProjectWidePreparesSkippedRoots(t *testing.T) {
	t.Parallel()
	prep := []string{"sh", "-c", `echo "ts-prepare dir=$(basename "$PWD")"`}
	wide := wideOverride([]string{"sh", "-c", "echo project-wide-ran"})
	off := map[string]model.ProfileOverride{"typescript": {L0: &[][]string{}}, model.ProjectWide: wide[model.ProjectWide]}
	for name, ov := range map[string]map[string]model.ProfileOverride{"commands-skipped": wide, "switched-off": off} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorldSeeded(t, nil, skippedRootSeed())
			ev, log := runProfiles(t, w, tsOnlyEslint(prep), ov)
			if ev.Name != model.EventCheckPass {
				t.Fatalf("event %+v\n%s", ev, log)
			}
			mustHave(t, log, "ts-prepare dir=web", "project-wide-ran")
			if strings.Index(log, "ts-prepare dir=web") > strings.Index(log, "project-wide-ran") || strings.Contains(log, "ts-eslint dir=web") {
				t.Errorf("prepare must precede the project-wide step and no root command may run:\n%s", log)
			}
		})
	}
	t.Run("no-project-wide-step", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, skippedRootSeed())
		ev, log := runProfiles(t, w, tsOnlyEslint(prep), nil)
		if ev.Name != model.EventCheckPass || strings.Contains(log, "ts-prepare dir") {
			t.Errorf("event %+v: nothing may be prepared without project-wide steps:\n%s", ev, log)
		}
	})
	t.Run("tool-gate-skip", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, map[string]string{"web/package.json": `{"packageManager": "pnpm@9.1.0"}`, "web/src/a.ts": "x\n", "mise.toml": "[tools]\ngo = \"1.21\"\n"})
		_, log := runProfiles(t, w, tsOnlyEslint(prep), wide)
		if strings.Contains(log, "ts-prepare dir") {
			t.Errorf("a root skipped for its undeclared tool was prepared:\n%s", log)
		}
	})
}

// test:l0-prepare-failure-carries-output (D-350): a failing prepare is an infra
// event whose Detail carries the tail of the command's output, so the owner sees
// why (not only "cache not warm?").
func TestL0PrepareFailureCarriesOutput(t *testing.T) {
	t.Parallel()
	prep := []string{"sh", "-c", "echo 'error: lockfile had changes'; echo 'bun: offline cache miss' >&2; exit 1"}
	w := newWorldSeeded(t, nil, skippedRootSeed())
	ev, log := runProfiles(t, w, tsOnlyEslint(prep), wideOverride([]string{"sh", "-c", "true"}))
	if ev.Name != model.EventInfra {
		t.Fatalf("event %+v\n%s", ev, log)
	}
	mustHave(t, ev.Detail, "L0 prepare", "error: lockfile had changes", "bun: offline cache miss")
}

// test:l0-nice-exec-failure-vs-command-exit-127 (D-350): with the low-priority
// wrapper, only nice itself failing to exec the command is "cannot be started"
// (infra); a command that runs and exits 127 because an inner program is missing
// is an ordinary check failure carrying its output.
func TestL0NiceExecFailureVsCommandExit127(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"extra.go": "package sum\n"})
	r := w.req()
	r.Commands = [][]string{{"nosuchprog-zz", "--flag"}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventInfra || !strings.Contains(ev.Detail, "cannot be started") {
		t.Fatalf("event %+v err %v, want infra cannot be started", ev, err)
	}
	r.Commands = [][]string{{"sh", "-c", "echo 'vite: command not found' >&2; exit 127"}}
	ev, err = Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckFail || !strings.Contains(ev.LogTail, "vite: command not found") {
		t.Fatalf("event %+v err %v, want check_fail with the output", ev, err)
	}
}
