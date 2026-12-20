package nodemods

import (
	"os"
	"path/filepath"
	"testing"
)

// test:node-modules-links-of-an-older-version-dropped (D-180): a checkout that
// outlives the version it was linked to is synced against a new version whose
// capture failed (a pending entry): the links of ours there are removed so
// nothing dangles, a real node_modules is left alone, and the entry is never
// Captured so the next warm-up retries.
func TestNodeModulesLinksOfAnOlderVersionDropped(t *testing.T) {
	t.Parallel()
	master, ver, _, _, p := captured(t)
	co := checkout(t)
	if !Sync(ver, co)["web"] {
		t.Fatal("not linked to the old version")
	}
	next := filepath.Join(master, "v-1")
	if err := os.MkdirAll(next, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := Record{"web": p.Pending()}
	if err := SaveRecord(next, rec); err != nil {
		t.Fatal(err)
	}
	if rec.Captured(next, "web", p) {
		t.Fatal("a pending entry counts as captured: the next warm-up would not retry")
	}
	if linked := Sync(next, co); len(linked) != 0 {
		t.Fatalf("linked = %v from a version without the unit", linked)
	}
	for _, q := range []string{"node_modules", "web/node_modules"} {
		if exists(filepath.Join(co, q)) {
			t.Errorf("%s still there: links of the old version dangle", q)
		}
	}
	co2 := checkout(t)
	write(t, co2, map[string]string{"web/node_modules/own/index.js": "mine\n"})
	Sync(next, co2)
	if b, err := os.ReadFile(filepath.Join(co2, "web/node_modules/own/index.js")); err != nil || string(b) != "mine\n" {
		t.Errorf("a real node_modules was touched: %q %v", b, err)
	}
}

// test:node-modules-stale-links-in-a-marked-dir-are-replaced (D-563): a pnpm
// that ran in a checkout whose unit lacked a member (D-557) left its own
// relative links in that member's node_modules, next to our marker. They are
// not ours and not a real install: the unit links over them instead of giving
// up and dropping the root's links too, which left a Run (the reviewer) a
// node_modules with neither .bin nor .pnpm. A real entry there is still kept.
func TestNodeModulesStaleLinksInAMarkedDirAreReplaced(t *testing.T) {
	t.Parallel()
	master, ver, _, rec, _ := captured(t)
	co := checkout(t)
	write(t, co, map[string]string{"web/node_modules/" + Marker: rec["web"].Dir + "\n"})
	for _, l := range []string{"dep", "gone"} {
		if err := os.Symlink("../../node_modules/.pnpm/dep@1/node_modules/dep", filepath.Join(co, "web/node_modules", l)); err != nil {
			t.Fatal(err)
		}
	}
	if linked := Sync(ver, co); !linked["web"] {
		t.Fatalf("linked = %v, want web: stale links of pnpm blocked the unit", linked)
	}
	for _, p := range []string{"node_modules/.pnpm", "node_modules/.bin", "web/node_modules/dep"} {
		if !isLink(filepath.Join(co, p)) {
			t.Errorf("%s is not a link", p)
		}
	}
	got, err := filepath.EvalSymlinks(filepath.Join(co, "web/node_modules/dep/index.js"))
	want, _ := filepath.EvalSymlinks(filepath.Join(master, "v-0", StoreDir, rec["web"].Dir, "node_modules/.pnpm/dep@1/node_modules/dep/index.js"))
	if err != nil || got != want {
		t.Errorf("web dep resolves to %q (%v), want %q", got, err, want)
	}
	if !exists(filepath.Join(co, "web/node_modules/gone")) {
		t.Error("a link that is not part of the unit was removed")
	}

	co2 := checkout(t)
	write(t, co2, map[string]string{"web/node_modules/" + Marker: rec["web"].Dir + "\n", "web/node_modules/dep/own.js": "mine\n"})
	if linked := Sync(ver, co2); len(linked) != 0 {
		t.Fatalf("linked = %v over a real directory", linked)
	}
	if b, err := os.ReadFile(filepath.Join(co2, "web/node_modules/dep/own.js")); err != nil || string(b) != "mine\n" {
		t.Errorf("a real directory was touched: %q %v", b, err)
	}
}
