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

// testProfiles are the three profiles with sh stand-ins for the tools (pnpm,
// uv and eslint need not be installed): every command prints what it was
// given, so the log shows which commands ran, in which directory, with which
// substitutions.
func testProfiles() []model.Profile {
	say := func(tag string, args ...string) []string {
		return append([]string{"sh", "-c", `echo "` + tag + ` dir=$(basename "$PWD") args=$*"`, "sh"}, args...)
	}
	return []model.Profile{
		{Lang: "go", Markers: []string{"go.mod"}, Exts: []string{".go"}, Generated: []string{"**/*_gen.go"}, Tools: []string{"go"},
			FullOn: []string{"go.mod", "go.sum"},
			L0:     [][]string{say("go-l0", "{affected_go_packages}")}, Full: [][]string{say("go-full", "./...")}},
		{Lang: "typescript", Markers: []string{"package.json"}, RequireAlso: []string{"tsconfig.json"}, Exts: []string{".ts", ".tsx"},
			Generated: []string{"**/generated/**", "**/*.d.ts"}, Tools: []string{"node"},
			FullOn:        []string{"package.json", "pnpm-lock.yaml", "tsconfig*.json"},
			Prepare:       [][]string{say("ts-prepare", "{pm}")},
			L0:            [][]string{say("ts-tsc", "{pm}", "{root}"), say("ts-eslint", "{pm}", "eslint", "{files}"), say("ts-vitest", "{pm}", "{files}")},
			Full:          [][]string{say("ts-full", "{pm}", "{root}")},
			OptionalTools: map[string]string{"eslint": "package.json"}},
		{Lang: "python", Markers: []string{"pyproject.toml"}, Exts: []string{".py", ".pyi"}, Tools: []string{"uv"},
			FullOn: []string{"pyproject.toml", "uv.lock"},
			L0:     [][]string{say("py-ruff", "{files}"), say("py-pytest")}, Full: [][]string{say("py-full")}},
	}
}

func seedMultiLang() map[string]string {
	return map[string]string{
		"pa/a.go":               "package pa\n\nfunc A() int { return 1 }\n",
		"web/package.json":      `{"packageManager": "pnpm@9.1.0", "devDependencies": {"vitest": "1"}}`,
		"web/tsconfig.json":     "{}\n",
		"web/src/a.ts":          "export const a = 1\n",
		"web/src/b_gen.go":      "package x\n",
		"pyside/pyproject.toml": "[project]\nname = \"p\"\n",
		"pyside/a.py":           "x = 1\n",
		"mise.toml":             "[tools]\ngo = \"1.21\"\nnode = \"22\"\n",
	}
}

// l0Log runs the check stage with the profiles over the files the step
// changes and returns the L0 log of the Run.
func l0Log(t *testing.T, w *world, ov map[string]model.ProfileOverride, fullOn []string, change map[string]string) string {
	t.Helper()
	w.writeFiles(change)
	r := w.req()
	r.Commands, r.FullOn, r.Profiles, r.Override = nil, fullOn, testProfiles(), ov
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	return readLog(t, r)
}

func mustHave(t *testing.T, log string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(log, s) {
			t.Errorf("log lacks %q:\n%s", s, log)
		}
	}
}

func mustNot(t *testing.T, log string, bad ...string) {
	t.Helper()
	for _, s := range bad {
		if strings.Contains(log, s) {
			t.Errorf("log has %q:\n%s", s, log)
		}
	}
}

// test:l0-runs-only-touched-languages (D-135): a step that changes one root
// runs the commands of that root's language only, in that root's directory, and
// says why the others did not run.
func TestL0RunsOnlyTouchedLanguages(t *testing.T) {
	t.Parallel()
	t.Run("typescript only", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, seedMultiLang())
		log := l0Log(t, w, nil, nil, map[string]string{"web/src/a.ts": "export const a = 2\n"})
		mustHave(t, log, "# l0 go .: untouched", "# l0 python pyside: untouched", "# l0 typescript web: 1 changed file(s)",
			"ts-prepare dir=web args=pnpm",
			"ts-tsc dir=web args=pnpm web", // {pm} from packageManager, {root} relative to the repo
			"ts-vitest dir=web args=pnpm src/a.ts",
			"$ sh -c echo \"ts-eslint", "# skipped: eslint is not declared in package.json of web")
		mustNot(t, log, "go-l0", "py-ruff", "ts-full")
	})
	t.Run("go only", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, seedMultiLang())
		log := l0Log(t, w, nil, nil, map[string]string{"pa/a.go": "package pa\n\nfunc A() int { return 2 }\n"})
		mustHave(t, log, "# l0 go .: 1 changed file(s)", "go-l0 dir=", "args=./pa", "# l0 typescript web: untouched")
		mustNot(t, log, "ts-tsc", "py-ruff")
	})
	t.Run("generated and docs files touch nothing", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, seedMultiLang())
		log := l0Log(t, w, nil, nil, map[string]string{"web/src/b_gen.go": "package x\n\nvar Y = 1\n", "README.md": "hi\n"})
		mustHave(t, log, "# l0 go .: untouched", "# l0 typescript web: untouched", "# l0 python pyside: untouched")
		mustNot(t, log, "go-l0", "ts-tsc")
	})
}

// A language whose tools mise.toml does not declare is skipped and the skip is
// written down (D-135: report only for projects that do not declare uv yet);
// an explicit [profile.<lang>] l0 of the project runs it anyway.
func TestL0SkipsLanguageWithoutMiseTools(t *testing.T) {
	t.Parallel()
	change := map[string]string{"pyside/a.py": "x = 2\n"}
	w := newWorldSeeded(t, nil, seedMultiLang())
	log := l0Log(t, w, nil, nil, change)
	mustHave(t, log, "# l0 python pyside: skipped: tool uv is not declared in mise.toml (OB-9)")
	mustNot(t, log, "py-ruff")

	w = newWorldSeeded(t, nil, seedMultiLang())
	own := [][]string{{"sh", "-c", `echo "own dir=$(basename "$PWD") args=$*"`, "sh", "{files}"}}
	log = l0Log(t, w, map[string]model.ProfileOverride{"python": {L0: &own}}, nil, change)
	mustHave(t, log, "own dir=pyside args=a.py")
}

// test:l0-excluded-root-runs-nothing (D-201): a root the project leaves out
// with [profile.<lang>] exclude_roots (or does not list in roots) gets no
// command, even when the step changed its files; the other roots of the same
// language still run.
func TestL0ExcludedRootRunsNothing(t *testing.T) {
	t.Parallel()
	seed := func() map[string]string {
		s := seedMultiLang()
		s["tools/golden/pyproject.toml"] = "[project]\nname = \"g\"\n"
		s["tools/golden/g.py"] = "x = 1\n"
		return s
	}
	change := map[string]string{"pyside/a.py": "x = 2\n", "tools/golden/g.py": "x = 2\n"}
	own := [][]string{{"sh", "-c", `echo "own dir=$(basename "$PWD") args=$*"`, "sh", "{files}"}}
	for name, ov := range map[string]model.ProfileOverride{
		"exclude_roots": {L0: &own, ExcludeRoots: []string{"tools/golden"}},
		"roots":         {L0: &own, Roots: []string{"pyside"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorldSeeded(t, nil, seed())
			log := l0Log(t, w, map[string]model.ProfileOverride{"python": ov}, nil, change)
			mustHave(t, log, "# l0 python pyside: 1 changed file(s)", "own dir=pyside args=a.py")
			mustNot(t, log, "tools/golden", "dir=golden", "g.py")
		})
	}
	t.Run("not excluded", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, seed())
		log := l0Log(t, w, map[string]model.ProfileOverride{"python": {L0: &own}}, nil, change)
		mustHave(t, log, "own dir=pyside args=a.py", "own dir=golden args=g.py")
	})
}

// Changes to a full_on file of the root, or to a file matching the project's
// l0_full_on, make the language run its full commands.
func TestL0FullOnRunsFullCommands(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	log := l0Log(t, w, nil, nil, map[string]string{"web/tsconfig.json": `{"strict": true}`})
	mustHave(t, log, "# l0 typescript web: full_on hit: tsconfig.json", "ts-full dir=web args=pnpm web")
	mustNot(t, log, "ts-tsc", "ts-vitest")

	w = newWorldSeeded(t, nil, seedMultiLang())
	log = l0Log(t, w, nil, []string{"pa/**"}, map[string]string{"pa/a.go": "package pa\n\nfunc A() int { return 3 }\n"})
	mustHave(t, log, "go-l0 dir=", "args=./...")
	mustNot(t, log, "args=./pa")
}

// Back-compat: the project's top-level l0, folded into the go override by the
// caller, replaces the go profile's commands, in the checkout root, and an
// empty [profile.typescript] l0 switches that language off.
func TestL0OverrideAndLegacyTopLevel(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	legacy := [][]string{{"sh", "-c", `echo "legacy dir=$(basename "$PWD") args=$*"`, "sh", AffectedPlaceholder}}
	off := [][]string{}
	ov := map[string]model.ProfileOverride{"go": {L0: &legacy}, "typescript": {L0: &off}}
	log := l0Log(t, w, ov, nil, map[string]string{
		"pa/a.go": "package pa\n\nfunc A() int { return 4 }\n", "web/src/a.ts": "export const a = 3\n"})
	mustHave(t, log, "legacy dir=", "args=./pa", "# l0 typescript web: skipped: commands switched off")
	mustNot(t, log, "go-l0", "ts-tsc")
}

// Without profiles the L0 is the configured commands, as before D-135.
func TestL0WithoutProfilesIsTheConfiguredCommands(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	w.writeFiles(map[string]string{"web/src/a.ts": "export const a = 5\n"})
	r := w.req()
	r.Commands = [][]string{{"sh", "-c", `echo "plain dir=$(basename "$PWD")"`}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	b, _ := os.ReadFile(filepath.Join(r.RunDir, L0LogFile))
	mustHave(t, string(b), "plain dir=l0")
}

// The warm-up of the language roots of a checkout: the profile's commands with
// {pm} expanded from package.json, the profile's caches by directory name, go
// left to its own steps.
func TestLangWarmsExpandsPackageManager(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	for name, body := range seedMultiLang() {
		testkit.WriteFileMode(t, filepath.Join(src, name), body, 0o600)
	}
	ps := testProfiles()
	for i := range ps {
		ps[i].Warm = [][]string{{"{pm}", "install", "--root", "{root}"}}
		ps[i].Caches = map[string]string{"CACHE_" + strings.ToUpper(ps[i].Lang): "cache/<project>/" + ps[i].Lang + "-store"}
	}
	got := LangWarms(ps, src)
	if len(got) != 2 {
		t.Fatalf("warms %+v, want typescript and python (go has its own steps)", got)
	}
	ts, py := got[1], got[0] // sorted by language: python, typescript
	if py.Lang != "python" || ts.Lang != "typescript" {
		t.Fatalf("order %s %s", py.Lang, ts.Lang)
	}
	if ts.Dir != "web" || strings.Join(ts.Commands[0], " ") != "pnpm install --root web" || ts.Caches["CACHE_TYPESCRIPT"] != "typescript-store" {
		t.Errorf("typescript warm %+v", ts)
	}
	if py.Dir != "pyside" || strings.Join(py.Commands[0], " ") != "npm install --root pyside" {
		t.Errorf("python warm %+v (no package.json: npm)", py)
	}
}

// D-359: npm roots warm with `npm ci` (or `npm install` without a lock); pnpm unchanged; D-544: bun copies (--backend=copyfile).
func TestLangWarmsSpeakNpmForNpmRoots(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	for name, body := range map[string]string{
		"locked/package.json": "{}", "locked/package-lock.json": "{}", "locked/tsconfig.json": "{}", "locked/a.ts": "",
		"bare/package.json": "{}", "bare/tsconfig.json": "{}", "bare/a.ts": "",
		"pn/package.json": `{"packageManager": "pnpm@9.1.0"}`, "pn/tsconfig.json": "{}", "pn/a.ts": "", "bn/package.json": `{"packageManager": "bun@1.4.5"}`, "bn/tsconfig.json": "{}", "bn/a.ts": "",
	} {
		testkit.WriteFileMode(t, filepath.Join(src, name), body, 0o600)
	}
	ps := testProfiles()
	for i := range ps {
		ps[i].Warm = [][]string{{"{pm}", "install", "--frozen-lockfile"}}
	}
	got := map[string]string{}
	for _, l := range LangWarms(ps, src) {
		got[l.Dir] = strings.Join(l.Commands[0], " ")
	}
	if got["locked"] != "npm ci" || got["bare"] != "npm install" || got["pn"] != "pnpm install --frozen-lockfile" || got["bn"] != "bun install --frozen-lockfile --backend=copyfile" {
		t.Errorf("warm commands %v", got)
	}
}

// A deleted file is a change (its root is touched) but no command is given a
// path that no longer exists.
func TestL0DeletedFileIsNotPassedToLinters(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	if err := os.Remove(filepath.Join(w.sess.Dir, "web", "src", "a.ts")); err != nil {
		t.Fatal(err)
	}
	log := l0Log(t, w, nil, nil, map[string]string{})
	mustHave(t, log, "# l0 typescript web: 1 changed file(s)", "ts-tsc dir=web", "no changed file of the root is left to name in {files}")
	mustNot(t, log, "ts-vitest dir=web")
}

// test:l0-skips-vendored-directories (D-440): an installed dependency or a
// generated environment inside the checkout is never a root, so the L0 plan
// has no root and no prepare step in it.
func TestL0SkipsVendoredDirectories(t *testing.T) {
	t.Parallel()
	seed := seedMultiLang()
	for _, d := range []string{"web/node_modules/dep", "web/node_modules/@s/pkg", "pyside/.venv/lib/x"} {
		seed[d+"/package.json"] = `{"name": "vendored"}`
		seed[d+"/tsconfig.json"] = "{}\n"
		seed[d+"/src/v.ts"] = "export const v = 1\n"
	}
	seed["pyside/.venv/lib/x/pyproject.toml"] = "[project]\nname = \"v\"\n"
	w := newWorldSeeded(t, nil, seed)
	log := l0Log(t, w, nil, nil, map[string]string{"web/src/a.ts": "export const a = 2\n"})
	mustHave(t, log, "# l0 typescript web: 1 changed file(s)", "ts-prepare dir=web args=pnpm")
	mustNot(t, log, "node_modules", ".venv")
}
