package launch

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// D-346: the variables a profile lists in tool_env (rustup's home for rust) are
// taken from `mise env --json` and handed on with the toolchain, and their
// directories become readable; every other variable mise prints (CARGO_HOME,
// project [env] values, MISE_*) stays out.
func TestMiseForwardsDeclaredToolEnv(t *testing.T) {
	t.Parallel()
	root := realDir(t, t.TempDir())
	rustup := realDir(t, filepath.Join(root, "rustup"))
	cargoHome := realDir(t, filepath.Join(root, "cargo"))
	install := realDir(t, filepath.Join(root, "installs/rust/stable"))
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "mise.toml"), []byte("[tools]\nrust = \"stable\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin, _ := fakeMise(t,
		`{"PATH":"`+filepath.Join(cargoHome, "bin")+`:/usr/bin","RUSTUP_HOME":"`+rustup+`","CARGO_HOME":"`+cargoHome+`","SECRET_FROM_ENV":"x"}`, "",
		`{"rust":[{"version":"stable","install_path":"`+install+`","installed":true}]}`)
	realDir(t, filepath.Join(cargoHome, "bin"))
	m := Mise{Bin: bin, EmptyConfig: filepath.Join(t.TempDir(), "c.toml"), ToolEnv: []string{"RUSTUP_HOME"},
		Environ: func() []string { return []string{"HOME=/h"} }}
	tc, err := m.Toolchain(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"RUSTUP_HOME": rustup}; !reflect.DeepEqual(tc.Env, want) {
		t.Errorf("Env = %v, want %v", tc.Env, want)
	}
	found := false
	for _, r := range tc.Read {
		found = found || r == rustup
	}
	if !found {
		t.Errorf("Read = %v lacks the rustup home %s", tc.Read, rustup)
	}
	// Without a declaration nothing is forwarded.
	m.ToolEnv = nil
	if tc, err := m.Toolchain(context.Background(), repo); err != nil || len(tc.Env) != 0 {
		t.Errorf("undeclared: env %v err %v", tc.Env, err)
	}
}
