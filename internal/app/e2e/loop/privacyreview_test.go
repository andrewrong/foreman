package loop

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/testkit"
)

// The running daemon reviews the public repositories of privguard once, leaves
// a note about a finding and shows the run in "foreman status" (D-660).
func TestPrivacyReviewDailyLoop(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "privguard")
	testkit.WriteFile(t, program, "#!/bin/sh\ni=10\nwhile [ $i -lt 90 ]; do echo \"notes.md@1a2b3c4:$i: account: MATCHEDTEXT [0011aa$i]\"; i=$((i+1)); done\nexit 1\n")
	if err := os.Chmod(program, 0o700); err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, filepath.Join(dir, "config.toml"), "version = 1\n[[repo]]\nname = \"alpha\"\npath = \"/src/alpha\"\nvisibility = \"public\"\n")
	testkit.WriteFile(t, filepath.Join(dir, "review", "alpha.json"), `{"version":1,"position":{"done":"abc"}}`)
	s := NewScenarioTuned(t, NoSeed, func(c *app.Config) {
		c.PrivacyReview = schema.PrivacyReview{Program: program, Home: dir, At: "00:00"}
	})
	sv := Serve(t, s.App, s.Cfg, s.Clk, time.Hour, nil)
	<-sv.Ticks
	notes, err := note.Store{DB: s.App.Stores.Work, Clock: s.Clk}.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The fixture's own L0 fails, which leaves its D-682 note: not a review note.
	notes = slices.DeleteFunc(notes, func(n note.Note) bool { return strings.Contains(n.Text, "主干上有测试失败") })
	if len(notes) != 1 || !strings.Contains(notes[0].Text, "alpha notes.md@1a2b3c4:10 account [0011aa10]") {
		t.Fatalf("notes = %+v", notes)
	}
	// The note has no room for all of them and says so; the daemon's log has
	// every one, with no matched text (D-691).
	body := notes[0].Text
	listed := strings.Count(body, "\n- ")
	if len(body) > note.MaxText || listed >= 80 || !strings.HasSuffix(body, fmt.Sprintf("\n还有 %d 处未列出", 80-listed)) {
		t.Errorf("%d bytes, %d listed: %q", len(body), listed, body)
	}
	log := sv.Out.String()
	if n := strings.Count(log, "privacy review finding (new): alpha "); n != 80 {
		t.Errorf("%d findings logged, want 80", n)
	}
	for _, s := range []string{body, log} {
		if strings.Contains(s, "MATCHEDTEXT") {
			t.Errorf("matched text left the review: %q", s)
		}
	}
	// The status API of the daemon, over its own review state.
	home := testkit.ShortDir(t, "pr")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	src := server.Source{Work: s.App.Stores.Work, Clock: s.Clk, Home: home, Alive: stages.ProcAlive,
		Privacy: func() []string { return s.App.Privacy.Lines(s.App.Stores.Global) }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	var status bytes.Buffer
	if err := client.Status(context.Background(), home, s.Clk, time.UTC, stages.ProcAlive, &status); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"隐私复查\n  ", "alpha", "发现 80 处（新增 80，此前已报仍未处理 0）"} {
		if !strings.Contains(status.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, status.String())
		}
	}
	sv.Stop()
}
