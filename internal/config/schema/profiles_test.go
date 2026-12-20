package schema

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func realProfiles(t *testing.T) []model.Profile {
	t.Helper()
	ps, err := LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

// The shipped profiles load, name the first languages (D-135, D-346), carry
// rules short enough for context.md (<= 1.5k tokens, checked as 6000 bytes) and
// build the commands of profiles.yaml.
func TestProfilesLoadAndBuildCommands(t *testing.T) {
	t.Parallel()
	ps := realProfiles(t)
	var langs []string
	for _, p := range ps {
		langs = append(langs, p.Lang)
		if n := len(p.Rules); n == 0 || n > 6000 {
			t.Errorf("%s rules are %d bytes", p.Lang, n)
		}
	}
	if !slices.Equal(langs, []string{"go", "python", "rust", "typescript"}) {
		t.Fatalf("languages %v", langs)
	}
	files := []string{"go.mod", "main.go", "web/package.json", "web/tsconfig.json", "web/src/a.ts", "pyside/pyproject.toml", "pyside/uv.lock", "pyside/app.py"}
	det := model.Detect(ps, files, "")
	plan := model.PlanL0(model.L0Spec{Profiles: ps, Roots: det.Roots, Changed: []string{"web/src/a.ts", "pyside/app.py", "main.go"},
		PM: func(model.Root) string { return "pnpm" }})
	got := map[string][]string{}
	for _, r := range plan {
		for _, c := range r.Cmds {
			got[r.Root.Lang] = append(got[r.Root.Lang], strings.Join(c.Argv, " "))
		}
	}
	want := map[string][]string{
		"go":         {"go vet " + model.PlaceholderGoPackages, "go test " + model.PlaceholderGoPackages},
		"typescript": {"pnpm install --frozen-lockfile --offline", "pnpm exec tsc --noEmit", "pnpm exec eslint src/a.ts", "pnpm exec vitest related --run src/a.ts"},
		"python":     {"uv run --frozen ruff check app.py", "uv run --frozen pytest"},
	}
	for l, w := range want {
		if !slices.Equal(got[l], w) {
			t.Errorf("%s commands %q, want %q", l, got[l], w)
		}
	}
	ts, _ := model.ProfileByLang(ps, "typescript")
	if model.CacheName(ts.Caches["npm_config_store_dir"]) != "pnpm-store" || ts.Warm[0][0] != "{pm}" {
		t.Errorf("typescript caches/warm: %+v %+v", ts.Caches, ts.Warm)
	}
	// D-547: pnpm 12 reads pnpm_config_* and ignores npm_config_store_dir; both
	// spellings name the same store, and pnpm 12's registry metadata (read by the
	// offline supply-chain check) has its own cache.
	if model.CacheName(ts.Caches["pnpm_config_store_dir"]) != "pnpm-store" || model.CacheName(ts.Caches["pnpm_config_cache_dir"]) != "pnpm-meta" {
		t.Errorf("typescript pnpm 12 caches: %+v", ts.Caches)
	}
}

// D-359: the typescript prepare is written for pnpm; with npm as {pm} it must be
// a command npm knows: `npm ci --offline` when a lock file is there (npm warns
// "Unknown cli config --frozen-lockfile" and does not install strictly from
// the lock otherwise), `npm install --offline` when none is. pnpm keeps its
// own flags. The commands are what the offline sandbox actually runs.
func TestTypescriptPrepareSpeaksNpmWhenPmIsNpm(t *testing.T) {
	t.Parallel()
	ps := realProfiles(t)
	det := model.Detect(ps, []string{"sdk/typescript/package.json", "sdk/typescript/tsconfig.json", "sdk/typescript/a.ts"}, "")
	prepare := func(pm string, lock bool) string {
		plan := model.PlanL0(model.L0Spec{Profiles: ps, Roots: det.Roots, Changed: []string{"sdk/typescript/a.ts"}, All: true,
			PM:     func(model.Root) string { return pm },
			Exists: func(f string) bool { return lock && f == "sdk/typescript/package-lock.json" }})
		for _, r := range plan {
			for _, c := range r.Cmds {
				if c.Prepare {
					return strings.Join(c.Argv, " ")
				}
			}
		}
		t.Fatalf("no prepare command in %+v", plan)
		return ""
	}
	for _, c := range []struct {
		pm   string
		lock bool
		want string
	}{
		{"npm", true, "npm ci --offline"},
		{"npm", false, "npm install --offline"},
		{"pnpm", true, "pnpm install --frozen-lockfile --offline"},
		{"yarn", true, "yarn install --frozen-lockfile --offline"},
	} {
		if got := prepare(c.pm, c.lock); got != c.want {
			t.Errorf("%s lock=%v: prepare %q, want %q", c.pm, c.lock, got, c.want)
		}
	}
}

func TestProfileFilesAreStrict(t *testing.T) {
	t.Parallel()
	fsys := func(toml string) fstest.MapFS {
		return fstest.MapFS{"go/profile.toml": {Data: []byte(toml)}, "go/rules.md": {Data: []byte("rules")}}
	}
	good := "lang = \"go\"\nmarkers = [\"go.mod\"]\nexts = [\".go\"]\nl0 = [[\"go\", \"test\"]]\nfull = [[\"go\", \"test\"]]\n"
	if _, err := LoadProfiles(fsys(good)); err != nil {
		t.Fatalf("good profile: %v", err)
	}
	for name, bad := range map[string]string{
		"unknown key": good + "colour = 1\n",
		"wrong lang":  strings.Replace(good, `lang = "go"`, `lang = "rust"`, 1),
		"no l0":       strings.Replace(good, "l0 = [[\"go\", \"test\"]]\n", "", 1),
	} {
		if _, err := LoadProfiles(fsys(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// [profile.<lang>] in a project file: known languages only, argv programs, an
// explicit empty list stays distinguishable from an absent key, and the legacy
// top-level l0 cannot be combined with [profile.go] l0.
func TestProjectProfileTables(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeOwner(t, home, nil)
	base := "repo_path = \"/work/demo\"\ngithub_repo = \"someone/demo\"\ndefault_branch = \"main\"\n"
	write(t, home, "projects/demo.toml", base+`
l0 = [["go", "test", "{affected_go_packages}"]]
l0_full_on = ["go.mod"]

[profile.typescript]
l0 = []
full = [["pnpm", "exec", "tsc"]]

[profile.python]
l0 = [["pytest", "-q"]]
roots = ["pyside"]
exclude_roots = ["tools/golden"]
`)
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	p := e.Projects["demo"]
	ts, py := p.Profile["typescript"], p.Profile["python"]
	if ts.L0 == nil || len(*ts.L0) != 0 || ts.Full == nil || py.Full != nil || py.L0 == nil {
		t.Fatalf("tables %+v", p.Profile)
	}
	if ov := ProfileOverrides(p)["python"]; ov.RootAllowed("tools/golden") || !ov.RootAllowed("pyside") || ov.RootAllowed("other") { // D-201
		t.Errorf("python override %+v", ov)
	}

	for name, body := range map[string]string{
		"unknown language": "l0 = [[\"go\", \"test\"]]\n[profile.cobol]\nl0 = [[\"x\"]]\n",
		"empty argv":       "l0 = [[\"go\", \"test\"]]\n[profile.python]\nl0 = [[]]\n",
		"both go l0":       "l0 = [[\"go\", \"test\"]]\n[profile.go]\nl0 = [[\"go\", \"vet\"]]\n",
		"absolute root":    "l0 = [[\"go\", \"test\"]]\n[profile.python]\nexclude_roots = [\"/x\"]\n",
		"escaping root":    "l0 = [[\"go\", \"test\"]]\n[profile.python]\nroots = [\"../x\"]\n",
		"unknown key":      "l0 = [[\"go\", \"test\"]]\n[profile.python]\nl1 = [[\"x\"]]\n",
	} {
		home := t.TempDir()
		writeOwner(t, home, nil)
		write(t, home, "projects/demo.toml", base+body)
		if _, err := Load(home); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestProfileOverridesFoldTopLevelL0(t *testing.T) {
	t.Parallel()
	l0 := [][]string{{"go", "test", "./..."}}
	off := [][]string{}
	o := ProfileOverrides(Project{L0: l0, Profile: map[string]ProfileTable{"typescript": {L0: &off}}})
	if o["go"].L0 == nil || len(*o["go"].L0) != 1 || o["typescript"].L0 == nil || len(*o["typescript"].L0) != 0 || o["python"].L0 != nil {
		t.Errorf("overrides %+v", o)
	}
}

// D-549: only the typescript profile carries a fetch command, and it is the
// one that downloads without installing or running any package script.
func TestTypescriptProfileFetchesWithPnpm(t *testing.T) {
	t.Parallel()
	for _, p := range realProfiles(t) {
		if p.Lang != "typescript" {
			if len(p.Fetch) != 0 {
				t.Errorf("%s has fetch commands %v; only pnpm fetch is known to run no dependency code", p.Lang, p.Fetch)
			}
			continue
		}
		if len(p.Fetch) != 1 || !slices.Equal(p.Fetch[0], []string{"pnpm", "fetch"}) {
			t.Errorf("typescript fetch = %v, want [[pnpm fetch]]", p.Fetch)
		}
	}
}
