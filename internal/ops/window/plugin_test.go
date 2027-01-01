package window

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The ability skills reach claude as a plugin of this one session: with
// --add-dir it asked whether to trust the directory, "No" being the default.
// test:window-abilities-load-as-plugin (D-717)
func TestWindowAbilitiesLoadAsPlugin(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	earlier := r.win("p0-req", filepath.Join("abilities", ".claude"))
	if err := os.MkdirAll(earlier, 0o700); err != nil {
		t.Fatal(err)
	}
	r.ok("_exec", "p0-req")

	root := r.flag("--plugin-dir")
	if root != r.win("p0-req", "abilities") || slices.Contains(r.argv, "--add-dir") {
		t.Errorf("want only the window's own abilities as a plugin: %q", r.argv)
	}
	var manifest struct{ Name string }
	if err := json.Unmarshal([]byte(r.read(filepath.Join(root, ".claude-plugin", "plugin.json"))), &manifest); err != nil || manifest.Name != "foreman" {
		t.Errorf("manifest %+v: %v", manifest, err)
	}
	contains(t, "skill", r.read(filepath.Join(root, "skills", "window-abilities", "SKILL.md")), "name: window-abilities\n")
	if _, err := os.Stat(earlier); err == nil {
		t.Error("the added directory of an earlier start is still there")
	}
}

// A running window that may lack its abilities is marked: one started with the
// added directory, where "No" was the default, or one whose skills could not be
// written.
// test:window-list-marks-missing-abilities (D-717)
func TestWindowListMarksMissingAbilities(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	marked := func() bool {
		t.Helper()
		r.agents = `[{"name":"p0-req"}]`
		defer func() { r.agents = "[]" }()
		r.ok("list")
		return strings.Contains(r.out.String(), staleMark)
	}
	prompt, abilities := r.launch("p0-req")
	diagnosing := r.read(filepath.Join(r.flag("--plugin-dir"), "skills", "diagnosing-bugs", "SKILL.md"))
	if marked() {
		t.Error("a window started now is marked")
	}
	// The record an --add-dir start left: the instructions alone.
	old := strings.ReplaceAll(prompt+abilities+diagnosing, shellQuote(r.exe), "foreman")
	r.write(r.win("p0-req", "instructions.sha256"), fmt.Sprintf("%x\n", sha256.Sum256([]byte(old))))
	if err := os.Remove(r.win("p0-req", "started.json")); err != nil {
		t.Fatal(err)
	}
	if marked() { // D-726: its mailbox reaches it, no reopening
		t.Error("a window started with --add-dir is marked")
	}

	if err := os.RemoveAll(r.win("p0-req", "abilities")); err != nil {
		t.Fatal(err)
	}
	r.write(r.win("p0-req", "abilities"), "in the way")
	r.ok("_exec", "p0-req")
	if slices.Contains(r.argv, "--plugin-dir") || !strings.Contains(r.errOut.String(), "能力说明 skill 未生成") {
		t.Fatalf("want a start without abilities that says so: %q %s", r.argv, r.errOut.String())
	}
	if !marked() {
		t.Error("a window started without its abilities is not marked")
	}
}
