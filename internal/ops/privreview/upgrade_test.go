package privreview

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/testkit"
)

// TestPrivacyReviewUpgradeKeepsPosition runs the daily job with the privguard
// program of the version go.mod pins, over a state file of the format the live
// config directory holds (version 1: position.done and findings without their
// text). The upgrade must send the new explanation to the model and only what
// was added since the recorded position, never the whole repository (D-685).
func TestPrivacyReviewUpgradeKeepsPosition(t *testing.T) {
	t.Parallel()
	r := newRig(t, time.Date(2026, 12, 29, 9, 30, 0, 0, time.Local))
	bin := t.TempDir()
	r.cfg.Program = filepath.Join(bin, "privguard")
	if out, err := exec.Command("go", "build", "-o", r.cfg.Program, "github.com/andrewrong/privguard/cmd/privguard").CombinedOutput(); err != nil {
		t.Fatalf("build privguard: %v\n%s", err, out)
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@users.noreply.github.com", "-c", "core.hooksPath=/dev/null"}, args...)...)
		c.Dir = repo
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(file, text string) string {
		testkit.WriteFile(t, filepath.Join(repo, file), text+"\n")
		git("add", file)
		git("commit", "-q", "-m", "add "+file)
		return git("rev-parse", "HEAD")
	}
	git("init", "-q", "-b", "main")
	read := commit("old.txt", "an earlier line about a teapot")
	head := commit("new.txt", "a later line about a kettle")

	model := filepath.Join(bin, "model.sh")
	prompts := filepath.Join(bin, "prompts")
	testkit.WriteFileMode(t, model, "#!/bin/sh\ncat >> '"+prompts+"'\necho '{\"findings\":[]}'\n", 0o700)
	testkit.WriteFile(t, filepath.Join(r.cfg.Home, "config.toml"), "version = 1\n[[repo]]\nname = \"alpha\"\npath = '"+repo+"'\nvisibility = \"public\"\n[review]\ncommand = ['"+model+"']\n")
	testkit.WriteFile(t, filepath.Join(r.cfg.Home, "words", "global.txt"), "zork"+"wizard\n") // a public repository needs a list
	testkit.WriteFileMode(t, filepath.Join(r.cfg.Home, "review", "key"), strings.Repeat("k", 32), 0o600)
	state := filepath.Join(r.cfg.Home, "review", "alpha.json")
	testkit.WriteFile(t, state, `{"version":1,"position":{"done":"`+read+`"},"findings":[{"id":"0a1b2c3d","file":"old.txt","line":1,"commit":"`+read+`","code":"internal"}]}`)

	r.tick()

	sent, err := os.ReadFile(prompts)
	if err != nil {
		t.Fatalf("the model was not called: %v; status %q", err, r.status())
	}
	want(t, string(sent), "None of these is a finding by itself", "a later line about a kettle")
	if strings.Contains(string(sent), "teapot") || strings.Contains(string(sent), "old.txt") {
		t.Errorf("an already reviewed file was sent again:\n%s", sent)
	}
	var after struct {
		Version  int `json:"version"`
		Position struct {
			Done string `json:"done"`
		} `json:"position"`
	}
	b, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &after); err != nil || after.Version != 1 || after.Position.Done != head {
		t.Errorf("state %s (%v), want version 1 read up to %s", b, err, head)
	}
}
