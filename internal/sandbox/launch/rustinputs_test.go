package launch

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// D-346: the files that decide a rust root's caches (D-178 dep-inputs): the
// manifest, the lockfile and the toolchain pins; a changed lockfile changes the
// root's hash, so a Run no longer reads the shared cache in place.
func TestRustCacheInputs(t *testing.T) {
	t.Parallel()
	l := LangWarm{Lang: "rust", Dir: "."}
	got := langInputFiles(l)
	for _, f := range []string{"Cargo.toml", "Cargo.lock", "rust-toolchain.toml", "rust-toolchain", ".cargo/config.toml"} {
		if !slices.Contains(got, f) {
			t.Errorf("input files %v lack %s", got, f)
		}
	}
	src := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Cargo.toml", "[package]\nname = \"x\"\n")
	write("Cargo.lock", "version = 3\n")
	before := langHash(src, l)
	if before == "" {
		t.Fatal("no hash for a root with Cargo.toml and Cargo.lock")
	}
	write("Cargo.lock", "version = 4\n")
	if after := langHash(src, l); after == before || after == "" {
		t.Errorf("hash did not follow Cargo.lock: %q -> %q", before, after)
	}
}
