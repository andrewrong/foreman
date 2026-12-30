package loop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/report/digest"
	"github.com/andrewrong/foreman/internal/report/runrecord"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// The harness-backed Noter (D-206) over the resident loop: the daemon's own
// wiring launches a noter session of the scripted harness for an anomalous
// record, and the digest carries (or lacks) what came back.

// noteCap is the stored length cap of a note in runes (D-194 3); a clipped
// note ends in one more rune, the ellipsis.
const noteCap = 400

// noterWorld serves a scenario whose only requirement merged with a failed
// first CI round (an anomaly), with the noter role scripted as given.
func noterWorld(t *testing.T, sc scripted.Script) (*Scenario, *Serving) {
	t.Helper()
	s := NewScenarioTuned(t, NoSeed, nil)
	// The noter's run id is the longest one, so its short TMPDIR fits only under
	// a tmp root of at most 13 bytes; on macOS the sole such directory is
	// /tmp itself. Moved only now, after Compose: the daemon keeps sweeping its
	// own tmp root, never that shared one, while a session reads the variable
	// when it starts. The variable is process-wide: callers are not parallel.
	t.Setenv(shorttmp.RootEnv, "/tmp")
	s.Q.Push(api.RoleNoter, sc)
	r := &runRig{t: t, clk: s.Clk, st: s.App.Stores}
	r.req("R-noter-1", "merged", "")
	r.exec(`UPDATE pull_requests SET first_ci = 'fail' WHERE req_id = 'R-noter-1'`)
	return s, Serve(t, s.App, s.Cfg, s.Clk, app.DefaultTick, s.App.Sched.WaitSessions)
}

// digestOf sends the 09:00 digest of the day after the loop ran and returns
// its text.
func digestOf(t *testing.T, s *Scenario) string {
	t.Helper()
	rec := &runrecord.Recorder{DB: s.App.Stores.Work, Clock: s.Clk, Loc: time.UTC}
	var sent []string
	d := &digest.Digester{Work: s.App.Stores.Work, Global: s.App.Stores.Global, Clock: s.Clk, Loc: time.UTC, Projects: []string{"d"},
		Runs: rec.Section, Send: func(_ context.Context, text string) error { sent = append(sent, text); return nil }}
	ok, err := d.Tick(context.Background())
	if err != nil || !ok || len(sent) != 1 {
		t.Fatalf("digest tick: sent=%v err=%v (%d messages)", ok, err, len(sent))
	}
	return sent[0]
}

// A flagged record makes the daemon run a noter session; the text the model
// wrote is stored clipped to the cap and reaches the digest.
// test:run-noter-writes-capped-note
func TestRunNoterWritesCappedNote(t *testing.T) {
	long := strings.Repeat("字", 900)
	s, sv := noterWorld(t, scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/note.md", Content: long + "\n"}},
		{Finish: &scripted.Finish{Turns: 1, Text: "done"}},
	}})
	<-sv.Ticks
	sv.Step(25 * time.Hour)
	sv.Stop()
	var note string
	var n int
	Query(t, s.App, `SELECT COUNT(*) FROM run_notes`, &n)
	if n != 1 {
		var rc int
		Query(t, s.App, `SELECT COUNT(*) FROM run_records`, &rc)
		t.Fatalf("%d run notes, want 1 (records %d, noter launches %d)\n%s", n, rc, s.Q.Launches(api.RoleNoter), sv.Out.String())
	}
	Query(t, s.App, `SELECT note FROM run_notes`, &note)
	if got := utf8.RuneCountInString(note); got != noteCap+1 || !strings.HasSuffix(note, "…") {
		t.Errorf("stored note has %d runes, want %d and an ellipsis", got, noteCap+1)
	}
	if !strings.HasPrefix(note, "字字字") {
		t.Errorf("stored note %q does not come from the model's file", note)
	}
	if got := s.Q.Launches(api.RoleNoter); got != 1 {
		t.Errorf("%d noter sessions, want 1", got)
	}
	if text := digestOf(t, s); !strings.Contains(text, "建议（首轮 CI 失败）：字字字") {
		t.Errorf("digest lacks the note:\n%s", text)
	}
}

// A noter session that fails leaves no note and does not touch the record or
// the digest.
// test:run-noter-model-error-keeps-digest
func TestRunNoterModelErrorKeepsDigest(t *testing.T) {
	code := 1
	ran := filepath.Join(t.TempDir(), "ran")
	s, sv := noterWorld(t, scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: ran, Content: "ran\n"}},
		{Exit: &code},
	}})
	<-sv.Ticks
	sv.Step(25 * time.Hour)
	sv.Stop()
	// A launch that fails before the model starts would also leave no note.
	if _, err := os.Stat(ran); err != nil {
		t.Fatalf("the noter session never ran (%d launches): %v\n%s", s.Q.Launches(api.RoleNoter), err, sv.Out.String())
	}
	var notes, recs int
	Query(t, s.App, `SELECT COUNT(*) FROM run_notes`, &notes)
	Query(t, s.App, `SELECT COUNT(*) FROM run_records WHERE req_id = 'R-noter-1'`, &recs)
	if notes != 0 || recs != 1 {
		t.Errorf("%d notes, %d records; want 0 and 1", notes, recs)
	}
	text := digestOf(t, s)
	if !strings.Contains(text, "需求记录") || !strings.Contains(text, "昨日结束 1 个") || strings.Contains(text, "建议") {
		t.Errorf("digest after a failed noter:\n%s", text)
	}
}
