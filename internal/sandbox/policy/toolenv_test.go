package policy

import (
	"strings"
	"testing"
)

// D-346: toolchain variables reach the command environment, but a language
// cache variable (CARGO_HOME) always points at the Run's cache, never at the
// toolchain's own directory, and reserved names cannot be overridden.
func TestToolchainEnvReachesCommandEnv(t *testing.T) {
	in := base(t)
	plain := map[string]string{} // the same policy without toolchain env: PATH is resolved (/bin may be /usr/bin)
	for _, kv := range mustNew(t, in).Env() {
		k, v, _ := strings.Cut(kv, "=")
		plain[k] = v
	}
	in.LangCaches = map[string]string{"CARGO_HOME": "cargo"}
	in = in.WithToolchainEnv(map[string]string{"RUSTUP_HOME": "/tc/rustup", "CARGO_HOME": "/tc/cargo", "PATH": "/evil", "HOME": "/evil"})
	pol := mustNew(t, in)
	got := map[string]string{}
	for _, kv := range pol.Env() {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	if got["RUSTUP_HOME"] != "/tc/rustup" {
		t.Errorf("RUSTUP_HOME = %q", got["RUSTUP_HOME"])
	}
	if got["CARGO_HOME"] != pol.LangCache("cargo") || strings.Contains(got["CARGO_HOME"], "/tc/") {
		t.Errorf("CARGO_HOME = %q, want the Run's cache %q", got["CARGO_HOME"], pol.LangCache("cargo"))
	}
	if got["PATH"] != plain["PATH"] || got["HOME"] != pol.Home() {
		t.Errorf("reserved variables overridden: PATH=%q HOME=%q", got["PATH"], got["HOME"])
	}
}
