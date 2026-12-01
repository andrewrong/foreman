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
