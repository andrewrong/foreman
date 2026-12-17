package repocheck

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

const repocheckPkg = "internal/repocheck"

// crossEdge is an allowed same-layer, cross-module import edge (a reading of
// the prose MD-* rules in modules.yaml allowed_deps). Empty fromPkgs/toPkgs
// mean "any package of the module".
type crossEdge struct {
	id       string
	from, to string // module names
	fromPkgs []string
	toPkgs   []string
}

// allowedCrossEdges: same-layer cross-module edges. Everything else on the same
// layer is forbidden (modules.yaml header). Cross-layer downward imports are
// always allowed, except where noted in the restriction functions below.
func allowedCrossEdges() []crossEdge {
	return []crossEdge{
		// MD-6: layer 2 modules may not import each other, except forge and harness
		// may import resource/gate and resource/meter.
		{"MD-6", "forge", "resource", nil, []string{"internal/resource/gate", "internal/resource/meter"}},
		{"MD-6", "harness", "resource", nil, []string{"internal/resource/gate", "internal/resource/meter"}},
		// MD-7: layer 3 cross-module edges: pipeline -> stage, role (called from
		// sched and recover); role -> stage only internal/stage/context.
		// stage, role, prod never import pipeline (no edge listed).
		{"MD-7", "pipeline", "stage", []string{"internal/pipeline/sched", "internal/pipeline/recover"}, nil},
		{"MD-7", "pipeline", "role", []string{"internal/pipeline/sched", "internal/pipeline/recover"}, nil},
		{"MD-7", "role", "stage", nil, []string{"internal/stage/context"}},
		// MD-9: layer 1 cross-module edge: config -> store (config/revision writes global.db).
		{"MD-9", "config", "store", []string{"internal/config/revision"}, nil},
		// D-490: the cli starts the web process (`foreman web`).
		{"D-490", "cli", "web", []string{"cmd/foreman"}, []string{"internal/web"}},
	}
}

// MD-1 (amended by D-490): internal/web may import only internal/api/client,
// the read-only keeper file reader internal/keeper/peek and layer 0 packages.
const md1Module = "web"

func md1Allow() []string {
	return []string{"internal/api/client", "internal/keeper/peek"}
}

// MD-11: in the stage and role modules sibling packages do not import each
// other; shared code lives only in the named package of each module.
func md11Shared() map[string]string {
	return map[string]string{"stage": "internal/stage/context", "role": "internal/role/shared"}
}

// MD-12: a package outside cli and repocheck imports at most this many
// repository packages from non-test files.
const md12MaxFanOut = 8

// MD-8: internal/pipeline/state imports no other package of the pipeline
// module except the pure leaf internal/pipeline/state/decide (D-099), which
// imports nothing of this repository except internal/spec/....
const (
	md8Pkg  = "internal/pipeline/state"
	md8Leaf = "internal/pipeline/state/decide"
	// md8Reader is the second leaf state may import: the read-only failure
	// records (C-03 split); it may import decide and lower layers.
	md8Reader = "internal/pipeline/state/failures"
)

// D-099 (2): internal/app/e2e/kit may be imported only by _test.go files
// under internal/app/e2e/.
const (
	kitPkg    = "internal/app/e2e/kit"
	kitUsers  = "internal/app/e2e"
	specGroup = "internal/spec"
)

// kitViolations reports imports of the e2e kit that D-099 (2) forbids: any
// non-test import, and any test import from outside internal/app/e2e/.
func kitViolations(from string, lp listedPkg, modPath string) []string {
	var out []string
	imports := func(list []string) bool {
		return slices.Contains(list, modPath+"/"+kitPkg)
	}
	if from != kitPkg && imports(lp.Imports) {
		out = append(out, fmt.Sprintf("%s imports %s from a non-test file (D-099)", from, kitPkg))
	}
	if !inPrefix(from, kitUsers) && (imports(lp.TestImports) || imports(lp.XTestImports)) {
		out = append(out, fmt.Sprintf("%s imports %s: only tests under %s/ may (D-099)", from, kitPkg, kitUsers))
	}
	return out
}

// D-470: internal/testkit holds test helpers shared by many packages. Only
// _test.go files may import it, from any package; it sits outside the layer
// and uses rules (those would forbid same-layer and non-listed test imports).
const testkitPkg = "internal/testkit"

// testkitViolations reports non-test imports of the testkit.
func testkitViolations(from string, lp listedPkg, modPath string) []string {
	if from != testkitPkg && slices.Contains(lp.Imports, modPath+"/"+testkitPkg) {
		return []string{fmt.Sprintf("%s imports %s from a non-test file (D-470)", from, testkitPkg)}
	}
	return nil
}

// MD-2: go-github / githubv4 may be imported only by internal/forge/*.
func isGithubClientImport(imp string) bool {
	return strings.Contains(imp, "/go-github") || strings.Contains(imp, "githubv4")
}

func inPrefix(pkg, prefix string) bool { return pkg == prefix || strings.HasPrefix(pkg, prefix+"/") }

func matches(pkg string, list []string) bool {
	if len(list) == 0 {
		return true
	}
	for _, p := range list {
		if pkg == p {
			return true
		}
	}
	return false
}

// MD-3, MD-4, MD-5 concern types, writers and file access and cannot be
// decided from imports; they are not checked here.

// findCycle returns one cycle in g as a node path, or nil.
func findCycle(g map[string][]string) []string {
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	var stack []string
	var cycle []string
	var visit func(n string) bool
	visit = func(n string) bool {
		color[n] = grey
		stack = append(stack, n)
		next := append([]string(nil), g[n]...)
		sort.Strings(next)
		for _, m := range next {
			switch color[m] {
			case grey:
				i := len(stack) - 1
				for stack[i] != m {
					i--
				}
				cycle = append(append([]string(nil), stack[i:]...), m)
				return true
			case white:
				if visit(m) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
		return false
	}
	keys := make([]string, 0, len(g))
	for k := range g {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if color[k] == white && visit(k) {
			return cycle
		}
	}
	return nil
}

// usesViolation implements MD-10 (module uses whitelist) and MD-11 (stage and
// role sibling packages do not import each other).
func usesViolation(from, to string, fm, tm *moduleDef) string {
	if fm == tm {
		if shared, ok := md11Shared()[fm.Module]; ok && from != to && to != shared {
			return fmt.Sprintf("%s imports sibling package %s: shared code goes only in %s (MD-11)", from, to, shared)
		}
		return ""
	}
	for _, u := range fm.Uses {
		if u == "*" || u == tm.Module {
			return ""
		}
	}
	return fmt.Sprintf("%s (%s) imports %s (%s): module %s is not in uses of %s (MD-10)", from, fm.Module, to, tm.Module, tm.Module, fm.Module)
}

// edgeViolation checks layer direction and the MD-* edge rules for one import.
func edgeViolation(from, to string, fm, tm *moduleDef) string {
	edge := fmt.Sprintf("%s (%s, layer %d) imports %s (%s, layer %d)", from, fm.Module, fm.Layer, to, tm.Module, tm.Layer)
	if from == md8Leaf && !inPrefix(to, specGroup) {
		return edge + ": state/decide may import only internal/spec/... of this repository (MD-8, D-099)"
	}
	if fm == tm {
		if from == md8Pkg && to != from && to != md8Leaf && to != md8Reader && fm.Module == "pipeline" {
			return edge + ": pipeline/state must not import other pipeline packages except state/decide and state/failures (MD-8)"
		}
		return ""
	}
	if fm.Layer < tm.Layer {
		return edge + ": lower layer imports higher layer (C-04)"
	}
	if fm.Layer == tm.Layer {
		allowed := false
		for _, e := range allowedCrossEdges() {
			if e.from == fm.Module && e.to == tm.Module && matches(from, e.fromPkgs) && matches(to, e.toPkgs) {
				allowed = true
			}
		}
		if !allowed {
			return edge + ": same-layer cross-module edge not allowed by MD rules"
		}
	}
	if fm.Module == md1Module && !slices.Contains(md1Allow(), to) && tm.Layer != 0 {
		return edge + ": web may import only internal/api/client, internal/keeper/peek and layer 0 (MD-1)"
	}
	return ""
}

func TestModuleDeps(t *testing.T) {
	t.Parallel()
	v, err := depViolations(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

// hasGoCode reports whether dir holds a .go file. Test-only packages count:
// the e2e packages hold scenario tests only (modules.yaml, D-093).
func hasGoCode(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() && strings.HasSuffix(n, ".go") {
			return true
		}
	}
	return false
}

// packageExistenceViolations implements MD-15 (D-111): a listed package has
// code or is planned, and a planned package has no code yet.
func packageExistenceViolations(root string) ([]string, error) {
	mods, err := loadModules(root)
	if err != nil {
		return nil, err
	}
	planned := map[string]bool{}
	for _, p := range mods.Planned {
		planned[p.Package] = true
	}
	var out []string
	for _, m := range mods.Modules {
		for _, pkg := range m.Packages {
			code := hasGoCode(filepath.Join(root, filepath.FromSlash(pkg)))
			switch {
			case !code && !planned[pkg]:
				out = append(out, fmt.Sprintf("MD-15: %s has no Go files and is not in planned", pkg))
			case code && planned[pkg]:
				out = append(out, fmt.Sprintf("MD-15: %s is in planned but already has code; remove it from planned", pkg))
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func TestModulesPackagesExistOrPlanned(t *testing.T) {
	t.Parallel()
	v, err := packageExistenceViolations(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

func TestModulesPackagesDetectsViolations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"spec/design/modules.yaml": `
modules:
  - { module: a, layer: 0, uses: [], packages: [internal/a/ok, internal/a/missing, internal/a/stale, internal/a/later] }
planned:
  - { package: internal/a/later, by: "x" }
  - { package: internal/a/stale, by: "x" }
`,
		"internal/a/ok/p.go":    "package p\n",
		"internal/a/stale/p.go": "package p\n",
	})
	v, err := packageExistenceViolations(root)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(v, "\n")
	for _, want := range []string{"internal/a/missing has no", "internal/a/stale is in planned"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing violation %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "internal/a/ok") || strings.Contains(got, "internal/a/later") {
		t.Errorf("unexpected violation:\n%s", got)
	}
}

const fixtureModules = `
modules:
  - { module: clock,    layer: 0, uses: [], packages: [internal/clock] }
  - { module: spec,     layer: 0, uses: [clock], packages: [internal/spec/model] }
  - { module: testkit,  layer: 0, uses: [clock], packages: [internal/testkit] }
  - { module: big,      layer: 0, uses: [], packages: [internal/big/main, internal/big/p1, internal/big/p2, internal/big/p3, internal/big/p4, internal/big/p5, internal/big/p6, internal/big/p7, internal/big/p8, internal/big/p9] }
  - { module: store,    layer: 1, uses: [clock], packages: [internal/store/sqlite] }
  - { module: config,   layer: 1, uses: [clock, store, spec], packages: [internal/config/revision, internal/config/schema] }
  - { module: resource, layer: 2, uses: [clock, store], packages: [internal/resource/gate, internal/resource/ledger] }
  - { module: forge,    layer: 2, uses: [clock, resource, store], packages: [internal/forge/client] }
  - { module: harness,  layer: 2, uses: [clock, resource, spec], packages: [internal/harness/api] }
  - { module: pipeline, layer: 3, uses: [clock, spec, store, resource], packages: [internal/pipeline/state, internal/pipeline/state/decide, internal/pipeline/sched] }
  - { module: stage,    layer: 3, uses: [clock, spec, store, resource, forge, harness], packages: [internal/stage/code, internal/stage/check, internal/stage/context] }
  - { module: role,     layer: 3, uses: [clock, spec], packages: [internal/role/intake, internal/role/rescuer, internal/role/shared] }
  - { module: api,      layer: 4, uses: [clock, spec, store, config, pipeline], packages: [internal/api/client, internal/api/server] }
  - { module: keeper,   layer: 4, uses: [clock], packages: [internal/keeper/peek, internal/keeper/deploy] }
  - { module: webui,    layer: 0, uses: [], packages: [web] }
  - { module: web,      layer: 5, uses: [api, keeper, webui, clock], packages: [internal/web] }
  - { module: cli,      layer: 5, uses: ["*"], packages: [cmd/foreman, internal/app/e2e, internal/app/e2e/kit] }
package_limits: { non_test_lines: 3000, test_lines: 4500, file_lines: 600 }
`

const fixtureMod = "example.com/x"

// depFixture builds a repo where each package imports the listed packages
// (module-relative paths) and returns the violations found.
func depFixture(t *testing.T, imports map[string][]string, extra map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                   "module " + fixtureMod + "\n\ngo 1.27\n",
		"spec/design/modules.yaml": fixtureModules,
	}
	for pkg, imps := range imports {
		var b strings.Builder
		b.WriteString("package p\n")
		for _, i := range imps {
			if strings.Contains(i, ".") && !strings.HasPrefix(i, fixtureMod) {
				fmt.Fprintf(&b, "import _ %q\n", i)
			} else {
				fmt.Fprintf(&b, "import _ %q\n", fixtureMod+"/"+i)
			}
		}
		files[pkg+"/p.go"] = b.String()
	}
	for k, v := range extra {
		files[k] = v
	}
	writeFiles(t, root, files)
	v, err := depViolations(root)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(v, "\n")
}

func TestModuleDepsDetectsViolations(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		imports map[string][]string
		extra   map[string]string
		want    string // substring; empty means no violation expected
	}{
		{"clean", map[string][]string{
			"cmd/foreman":              {"internal/api/server", "internal/pipeline/sched", "internal/clock"},
			"internal/pipeline/sched":  {"internal/resource/gate", "internal/pipeline/state"},
			"internal/forge/client":    {"internal/resource/gate"},
			"internal/config/revision": {"internal/store/sqlite", "internal/config/schema"},
			"internal/web":             {"internal/api/client", "internal/clock", "internal/keeper/peek", "web"},
			"internal/stage/code":      {"internal/spec/model", "internal/stage/context", "internal/forge/client"},
			"internal/stage/check":     {"internal/stage/context"},
			"internal/stage/context":   {"internal/harness/api"},
			"internal/role/intake":     {"internal/role/shared"},
			"internal/role/rescuer":    {"internal/role/shared", "internal/spec/model"},
			"internal/big/main":        {"internal/big/p1", "internal/big/p2", "internal/big/p3", "internal/big/p4", "internal/big/p5", "internal/big/p6", "internal/big/p7", "internal/big/p8"},
		}, nil, ""},
		{"MD-10 pipeline to stage", map[string][]string{"internal/pipeline/sched": {"internal/stage/code"}}, nil, "MD-10"},
		{"MD-10 pipeline to forge", map[string][]string{"internal/pipeline/sched": {"internal/forge/client"}}, nil, "module forge is not in uses of pipeline (MD-10)"},
		{"MD-10 in a test file", map[string][]string{"internal/pipeline/sched": nil}, map[string]string{
			"internal/pipeline/sched/x_test.go": "package p\nimport _ \"" + fixtureMod + "/internal/harness/api\"\n",
		}, "MD-10"},
		{"MD-11 stage siblings", map[string][]string{"internal/stage/code": {"internal/stage/check"}}, nil, "sibling package internal/stage/check"},
		{"MD-11 shared imports a sibling", map[string][]string{"internal/stage/context": {"internal/stage/code"}}, nil, "MD-11"},
		{"MD-11 role siblings", map[string][]string{"internal/role/intake": {"internal/role/rescuer"}}, nil, "MD-11"},
		{"MD-12 fan-out", map[string][]string{"internal/big/main": {"internal/big/p1", "internal/big/p2", "internal/big/p3", "internal/big/p4", "internal/big/p5", "internal/big/p6", "internal/big/p7", "internal/big/p8", "internal/big/p9"}}, nil, "imports 9 repository packages, more than 8 (MD-12)"},
		{"MD-12 test imports do not count", map[string][]string{"internal/big/main": {"internal/big/p1"}}, map[string]string{
			"internal/big/main/x_test.go": "package p\nimport (\n_ \"" + fixtureMod + "/internal/big/p2\"\n_ \"" + fixtureMod + "/internal/big/p3\"\n_ \"" + fixtureMod + "/internal/big/p4\"\n_ \"" + fixtureMod + "/internal/big/p5\"\n_ \"" + fixtureMod + "/internal/big/p6\"\n_ \"" + fixtureMod + "/internal/big/p7\"\n_ \"" + fixtureMod + "/internal/big/p8\"\n_ \"" + fixtureMod + "/internal/big/p9\"\n)\n",
		}, ""},
		{"MD-12 cli is exempt", map[string][]string{"cmd/foreman": {"internal/big/p1", "internal/big/p2", "internal/big/p3", "internal/big/p4", "internal/big/p5", "internal/big/p6", "internal/big/p7", "internal/big/p8", "internal/big/p9"}}, nil, ""},
		{"unlisted package", map[string][]string{"internal/mystery": nil}, nil, "internal/mystery: package not listed"},
		{"import of unlisted", map[string][]string{"internal/clock": nil, "cmd/foreman": {"internal/mystery"}}, nil, "imports internal/mystery: package not listed"},
		{"upward import", map[string][]string{"internal/clock": {"internal/store/sqlite"}}, nil, "lower layer imports higher layer"},
		{"same-layer layer 0", map[string][]string{"internal/clock": {"internal/spec/model"}}, nil, "same-layer cross-module edge"},
		{"MD-6 forge to harness", map[string][]string{"internal/forge/client": {"internal/harness/api"}}, nil, "same-layer cross-module edge"},
		{"MD-6 forge to ledger", map[string][]string{"internal/forge/client": {"internal/resource/ledger"}}, nil, "same-layer cross-module edge"},
		{"MD-7 stage to pipeline", map[string][]string{"internal/stage/code": {"internal/pipeline/state"}}, nil, "same-layer cross-module edge"},
		{"MD-7 state to stage", map[string][]string{"internal/pipeline/state": {"internal/stage/code"}}, nil, "same-layer cross-module edge"},
		{"MD-8 state to sched", map[string][]string{"internal/pipeline/state": {"internal/pipeline/sched"}}, nil, "MD-8"},
		{"MD-8 state to decide", map[string][]string{"internal/pipeline/state": {"internal/pipeline/state/decide"}, "internal/pipeline/state/decide": {"internal/spec/model"}}, nil, ""},
		{"MD-8 decide to clock", map[string][]string{"internal/pipeline/state/decide": {"internal/clock"}}, nil, "state/decide may import only internal/spec"},
		{"MD-8 decide to state", map[string][]string{"internal/pipeline/state/decide": {"internal/pipeline/state"}}, nil, "state/decide may import only internal/spec"},
		{"D-099 kit from e2e test", map[string][]string{"internal/app/e2e": nil, "internal/app/e2e/kit": nil}, map[string]string{
			"internal/app/e2e/x_test.go": "package p\nimport _ \"" + fixtureMod + "/internal/app/e2e/kit\"\n",
		}, ""},
		{"D-099 kit from non-test file", map[string][]string{"internal/app/e2e": {"internal/app/e2e/kit"}, "internal/app/e2e/kit": nil}, nil, "from a non-test file (D-099)"},
		{"D-099 kit from other package", map[string][]string{"cmd/foreman": {"internal/app/e2e/kit"}, "internal/app/e2e/kit": nil}, nil, "from a non-test file (D-099)"},
		{"D-099 kit from other test", map[string][]string{"cmd/foreman": nil, "internal/app/e2e/kit": nil}, map[string]string{
			"cmd/foreman/x_test.go": "package p\nimport _ \"" + fixtureMod + "/internal/app/e2e/kit\"\n",
		}, "only tests under internal/app/e2e/ may (D-099)"},
		{"D-470 testkit from a same-layer test", map[string][]string{"internal/spec/model": nil, "internal/testkit": nil}, map[string]string{
			"internal/spec/model/x_test.go": "package p\nimport _ \"" + fixtureMod + "/internal/testkit\"\n",
		}, ""},
		{"D-470 testkit from a higher-layer test", map[string][]string{"internal/pipeline/sched": nil, "internal/testkit": nil}, map[string]string{
			"internal/pipeline/sched/x_test.go": "package p\nimport _ \"" + fixtureMod + "/internal/testkit\"\n",
		}, ""},
		{"D-470 testkit from non-test file", map[string][]string{"internal/pipeline/sched": {"internal/testkit"}, "internal/testkit": nil}, nil, "from a non-test file (D-470)"},
		{"D-470 testkit from cli non-test file", map[string][]string{"cmd/foreman": {"internal/testkit"}, "internal/testkit": nil}, nil, "from a non-test file (D-470)"},
		{"MD-9 schema to store", map[string][]string{"internal/config/schema": {"internal/store/sqlite"}}, nil, "same-layer cross-module edge"},
		{"MD-1 web to server", map[string][]string{"internal/web": {"internal/api/server"}}, nil, "MD-1"},
		{"MD-1 web to keeper deploy", map[string][]string{"internal/web": {"internal/keeper/deploy"}}, nil, "MD-1"},
		{"MD-1 web to forge", map[string][]string{"internal/web": {"internal/forge/client"}}, nil, "MD-1"},
		{"MD-2 go-github", map[string][]string{"internal/harness/api": {"github.com/google/go-github/v70/github"}}, nil, "MD-2"},
		{"repocheck imported", map[string][]string{"cmd/foreman": {"internal/repocheck"}, "internal/repocheck": nil}, nil, "must not be imported"},
		{"package cycle in module", map[string][]string{
			"internal/pipeline/sched": {"internal/pipeline/state"},
			"internal/pipeline/state": {"internal/pipeline/sched"},
		}, nil, "package import cycle"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := depFixture(t, c.imports, c.extra)
			if c.want == "" && got != "" {
				t.Errorf("unexpected violations:\n%s", got)
			}
			if c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("want violation containing %q, got:\n%s", c.want, got)
			}
		})
	}
	t.Run("repocheck exempt as importer", func(t *testing.T) {
		got := depFixture(t, map[string][]string{"internal/repocheck": {"internal/store/sqlite", "internal/web"}}, nil)
		if got != "" {
			t.Errorf("unexpected violations:\n%s", got)
		}
	})
}

func TestModuleDepsExternalTestPackage(t *testing.T) {
	t.Parallel()
	ext := func(pkg, imp string) string {
		return "package p_test\nimport _ \"" + fixtureMod + "/" + imp + "\"\n"
	}
	// package foo_test in dir foo importing foo is not a cycle.
	got := depFixture(t, map[string][]string{"internal/pipeline/state": nil}, map[string]string{
		"internal/pipeline/state/x_test.go": ext("state", "internal/pipeline/state"),
	})
	if got != "" {
		t.Errorf("external test package importing its own package reported: %s", got)
	}
	// foo_test -> bar -> foo is not a cycle either.
	got = depFixture(t, map[string][]string{
		"internal/pipeline/state": nil,
		"internal/pipeline/sched": {"internal/pipeline/state"},
	}, map[string]string{
		"internal/pipeline/state/x_test.go": ext("state", "internal/pipeline/sched"),
	})
	if strings.Contains(got, "cycle") {
		t.Errorf("foo_test -> bar -> foo reported as a cycle: %s", got)
	}
	// A real cycle is still found.
	got = depFixture(t, map[string][]string{
		"internal/pipeline/state": {"internal/pipeline/sched"},
		"internal/pipeline/sched": {"internal/pipeline/state"},
	}, map[string]string{
		"internal/pipeline/state/x_test.go": ext("state", "internal/pipeline/state"),
	})
	if !strings.Contains(got, "package import cycle") {
		t.Errorf("real cycle not reported: %s", got)
	}
}

func TestFindCycle(t *testing.T) {
	t.Parallel()
	if c := findCycle(map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}}); strings.Join(c, ">") != "a>b>c>a" {
		t.Errorf("cycle = %v", c)
	}
	if c := findCycle(map[string][]string{"a": {"b", "c"}, "b": {"c"}}); c != nil {
		t.Errorf("acyclic graph reported cycle %v", c)
	}
}
