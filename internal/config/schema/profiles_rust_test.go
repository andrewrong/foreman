package schema

import (
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func rustFiles() []string {
	return []string{"Cargo.toml", "Cargo.lock", "src/lib.rs", "crates/a/Cargo.toml", "crates/a/src/lib.rs",
		"python/pyproject.toml", "python/uv.lock", "python/app.py", "README.md"}
}

func rustPlan(t *testing.T, changed []string, mise map[string]bool) map[string]model.L0Root {
	t.Helper()
	ps := realProfiles(t)
	det := model.Detect(ps, rustFiles(), "")
	out := map[string]model.L0Root{}
	for _, r := range model.PlanL0(model.L0Spec{Profiles: ps, Roots: det.Roots, Changed: changed, MiseTools: mise}) {
		out[r.Root.Lang+" "+r.Root.Dir] = r
	}
	return out
}

func argvLines(r model.L0Root) []string {
	var out []string
	for _, c := range r.Cmds {
		out = append(out, strings.Join(c.Argv, " "))
	}
	return out
}

// D-346: a Cargo.toml marks a rust root; a crate below it is a workspace member,
// not a root of its own; a python/ subdirectory stays its own python root, and
// every .rs file belongs to the rust root.
func TestRustRootsFoldWorkspaceMembers(t *testing.T) {
	t.Parallel()
	ps := realProfiles(t)
	det := model.Detect(ps, rustFiles(), "")
	want := []model.Root{{Lang: "python", Dir: "python"}, {Lang: "rust", Dir: "."}}
	if !slices.Equal(det.Roots, want) {
		t.Fatalf("roots %+v, want %+v", det.Roots, want)
	}
	if len(det.NoProfile) != 0 {
		t.Errorf("rust must no longer be reported as a language without a profile: %+v", det.NoProfile)
	}
	for f, lang := range map[string]string{"src/lib.rs": "rust", "crates/a/src/lib.rs": "rust", "python/app.py": "python"} {
		if o, ok := model.Owner(ps, det.Roots, nil, f); !ok || o.Lang != lang {
			t.Errorf("owner of %s: %+v %v, want %s", f, o, ok, lang)
		}
	}
	// A nested go.mod stays a root: only languages that say so fold members.
	two := model.Detect(ps, []string{"go.mod", "a.go", "tools/go.mod", "tools/b.go"}, "")
	if !slices.Equal(two.Roots, []model.Root{{Lang: "go", Dir: "."}, {Lang: "go", Dir: "tools"}}) {
		t.Errorf("go roots %+v", two.Roots)
	}
}

// D-346: the L0 commands of a rust root, named exactly, run only when the step
// changed a file of that root, and only the touched language runs.
func TestRustL0Commands(t *testing.T) {
	t.Parallel()
	plan := rustPlan(t, []string{"crates/a/src/lib.rs"}, nil)
	want := []string{
		"cargo fmt --all --check",
		"cargo clippy --workspace --all-targets --locked -- -D warnings",
		"cargo test --workspace --locked",
	}
	if got := argvLines(plan["rust ."]); !slices.Equal(got, want) {
		t.Errorf("rust L0 %q, want %q", got, want)
	}
	if !plan["python python"].Untouched {
		t.Errorf("python root ran for a rust-only change: %+v", plan["python python"])
	}
	py := rustPlan(t, []string{"python/app.py"}, nil)
	if !py["rust ."].Untouched {
		t.Errorf("rust root ran for a python-only change: %+v", py["rust ."])
	}
}

// D-346: a manifest, lockfile or toolchain file anywhere in the workspace
// switches the root to its full commands (equal to the L0 ones: cargo has no
// per-file selection).
func TestRustFullOnManifestChanges(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"Cargo.lock", "Cargo.toml", "crates/a/Cargo.toml", "rust-toolchain.toml", "rust-toolchain", ".cargo/config.toml", "rustfmt.toml", ".rustfmt.toml", "clippy.toml", "build.rs", "crates/a/build.rs"} {
		r := rustPlan(t, []string{f}, nil)["rust ."]
		if r.Untouched || !r.Full || !strings.HasPrefix(r.Why, "full_on hit") {
			t.Errorf("%s: %+v, want a full_on hit", f, r)
		}
		if len(r.Cmds) != 3 || strings.Join(r.Cmds[2].Argv, " ") != "cargo test --workspace --locked" {
			t.Errorf("%s: commands %q", f, argvLines(r))
		}
	}
}

// D-346 / D-085: tools come from mise.toml only; a project that does not declare
// rust there gets the rust root skipped with the OB-9 reason, never a bare cargo.
func TestRustToolGateNamesMiseTool(t *testing.T) {
	t.Parallel()
	ps := realProfiles(t)
	rp, ok := model.ProfileByLang(ps, "rust")
	if !ok || !slices.Equal(rp.Tools, []string{"rust"}) {
		t.Fatalf("rust profile %+v", rp)
	}
	r := rustPlan(t, []string{"src/lib.rs"}, map[string]bool{"go": true})["rust ."]
	if !strings.Contains(r.Skip, "tool rust is not declared in mise.toml") || r.Runs() {
		t.Errorf("skip %q", r.Skip)
	}
	if r := rustPlan(t, []string{"src/lib.rs"}, map[string]bool{"rust": true})["rust ."]; !r.Runs() {
		t.Errorf("declared rust did not run: %+v", r)
	}
}

// D-346: CARGO_HOME and the target directory live in the project's warm cache
// (so the sandbox can write them and a Run clones them), and the warm-up
// fetches the locked crates and compiles the dependencies once.
func TestRustCachesAndWarm(t *testing.T) {
	t.Parallel()
	ps := realProfiles(t)
	rp, _ := model.ProfileByLang(ps, "rust")
	lc := model.LangCaches(ps)
	if lc["CARGO_HOME"] != "cargo" || lc["CARGO_TARGET_DIR"] != "cargo-target" {
		t.Errorf("lang caches %v", lc)
	}
	var warm []string
	for _, c := range rp.Warm {
		warm = append(warm, strings.Join(c, " "))
	}
	if want := []string{"cargo fetch --locked", "cargo test --workspace --no-run --locked"}; !slices.Equal(warm, want) {
		t.Errorf("warm %q, want %q", warm, want)
	}
	if n := len(rp.Rules); n == 0 || n > 6000 || !strings.HasPrefix(rp.Rules, "### Rust rules") {
		t.Errorf("rules: %d bytes, head %.20q", n, rp.Rules)
	}
}

// D-346: [profile.rust] is a known table of a project file (roots, exclude_roots, l0, full).
func TestProjectProfileTableAcceptsRust(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/demo.toml", "repo_path = \"/work/demo\"\ngithub_repo = \"someone/demo\"\ndefault_branch = \"main\"\n"+
		"l0 = [[\"cargo\", \"test\"]]\n[profile.rust]\nl0 = [[\"cargo\", \"test\"]]\nexclude_roots = [\"examples\"]\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if ov := ProfileOverrides(e.Projects["demo"])["rust"]; ov.L0 == nil || ov.RootAllowed("examples") {
		t.Errorf("rust override %+v", ov)
	}
}

// D-346: the rust profile names rustup's home as a toolchain variable; CARGO_HOME
// is not one (it is the profile's cache).
func TestRustToolEnvDeclared(t *testing.T) {
	t.Parallel()
	ps := realProfiles(t)
	if got := model.ToolEnv(ps); !slices.Equal(got, []string{"RUSTUP_HOME"}) {
		t.Errorf("tool env %v", got)
	}
}
