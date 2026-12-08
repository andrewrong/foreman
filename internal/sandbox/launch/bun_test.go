package launch

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, c := range files {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// test:package-manager-detects-bun (D-349): {pm} of a typescript root is bun
// when its package.json (or a workspace ancestor's) says packageManager bun, or
// when no packageManager is named and the root or an ancestor has a bun.lock or
// bun.lockb; a packageManager field still wins over a lockfile.
func TestPackageManagerDetectsBun(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	writeTree(t, repo, map[string]string{
		"field/package.json":         `{"packageManager": "bun@1.4.2"}`,
		"text/package.json":          `{}`,
		"text/bun.lock":              "{}",
		"bin/package.json":           `{}`,
		"bin/bun.lockb":              "",
		"ws/package.json":            `{}`,
		"ws/bun.lock":                "{}",
		"ws/app/package.json":        `{}`,
		"named/package.json":         `{"packageManager": "pnpm@9.1.0"}`,
		"named/bun.lock":             "{}",
		"plain/package.json":         `{}`,
		"plain/package-lock.json":    "{}",
		"mixed/package.json":         `{}`,
		"mixed/package-lock.json":    "{}",
		"mixed/bun.lock":             "{}",
		"deep/pkg/package.json":      `{}`,
		"deep/pkg/bun.lock":          "{}",
		"deep/pkg/sub/dir/index.mts": "",
	})
	for dir, want := range map[string]string{
		"field": "bun", "text": "bun", "bin": "bun", "ws/app": "bun", "named": "pnpm", "plain": "npm", "mixed": "npm",
		"deep/pkg/sub/dir": "bun",
	} {
		if got := PackageManager(repo, dir); got != want {
			t.Errorf("PackageManager(%s) = %s, want %s", dir, got, want)
		}
	}
}

// test:warm-inputs-include-bun-lock (D-349): a changed bun.lock, bun.lockb or
// bunfig.toml of a root changes the hash that decides whether its dependency
// cache is warmed again.
func TestWarmInputsIncludeBunLock(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"bun.lock", "bun.lockb", "bunfig.toml"} {
		src := t.TempDir()
		writeFiles(t, src, map[string]string{"package.json": "{}", name: "a\n"})
		l := LangWarm{Lang: "typescript", Dir: ".", Commands: [][]string{{"bun", "install", "--frozen-lockfile"}}}
		h := langHash(src, l)
		if h == "" {
			t.Fatalf("%s: no hash", name)
		}
		writeFiles(t, src, map[string]string{name: "b\n"})
		if langHash(src, l) == h {
			t.Errorf("a changed %s must change the language hash", name)
		}
	}
}
