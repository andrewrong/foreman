package policy

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func envMap(p Policy) map[string]string {
	m := map[string]string{}
	for _, kv := range p.Env() {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

// test:policy-mise-data-readable-offline (D-381): with the owner's mise data
// directory the sandbox reads it (read-only) and mise is pointed at it, trusts
// only the session repo, and runs offline without auto-install so a missing
// tool fails fast. Nothing else of the mise directories is granted.
func TestPolicyMiseDataReadableOffline(t *testing.T) {
	fx := newFixture(t)
	data := fx.p("h/.local/share/mise")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	in := fx.in
	in.Mise = MiseDirs{Data: data}
	pol := mustNew(t, in)
	if !slices.Contains(pol.AllowReadPaths(), data) {
		t.Errorf("allowRead %v lacks the mise data dir %s", pol.AllowReadPaths(), data)
	}
	raw, err := pol.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Filesystem struct {
			AllowWrite []string `json:"allowWrite"`
		} `json:"filesystem"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(st.Filesystem.AllowWrite, data) {
		t.Errorf("mise data dir %s is writable", data)
	}
	env := envMap(pol)
	want := map[string]string{
		"MISE_DATA_DIR": data, "MISE_OFFLINE": "1", "MISE_AUTO_INSTALL": "0", "MISE_EXEC_AUTO_INSTALL": "0",
		"MISE_NOT_FOUND_AUTO_INSTALL": "0", "MISE_TRUSTED_CONFIG_PATHS": in.SessionRepo,
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	for _, d := range []string{fx.p("h/.config/mise"), fx.p("h/.local/state/mise")} {
		if slices.Contains(pol.AllowReadPaths(), d) {
			t.Errorf("allowRead carries %s", d)
		}
	}
	if envMap(mustNew(t, fx.in))["MISE_DATA_DIR"] != "" {
		t.Errorf("MISE_DATA_DIR set without Inputs.Mise")
	}
}

// A mise data directory inside a secret directory is refused.
func TestPolicyMiseDataInSecretDirRefused(t *testing.T) {
	fx := newFixture(t)
	in := fx.in
	in.Mise = MiseDirs{Data: fx.p("h/.ssh/mise")}
	if _, err := New(in); err == nil {
		t.Fatal("New accepted a mise data dir under .ssh")
	}
}
