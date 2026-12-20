package cachecap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestCacheCapRemovesSupersededNpmUnits: D-554: an npm clone unit is a unit of
// the same record, so the cleanup that removes stale pnpm trees removes the npm
// tree an older lock left, and keeps the one the record names.
func TestCacheCapRemovesSupersededNpmUnits(t *testing.T) {
	master, ver := fakeMaster(t)
	live, old := unitDir(t, ver, "3e3aeb919da92c64"), unitDir(t, ver, "b507287d0fec0dea")
	rec := map[string]any{".": map[string]any{"kind": "npm", "base": ".", "members": []string{"."}, "files": []string{"package.json"},
		"hash": "3e3aeb919da92c640000", "dir": "3e3aeb919da92c64", "workspaces": []string{}}}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(ver, "node-inputs"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	rep := Trim(master, Options{CapBytes: 1 << 40, Now: now()})
	if !exists(live) {
		t.Error("the npm unit the record names was removed")
	}
	if exists(old) || rep.Dirs != 1 {
		t.Errorf("superseded npm unit still there (dirs=%d)", rep.Dirs)
	}
}
