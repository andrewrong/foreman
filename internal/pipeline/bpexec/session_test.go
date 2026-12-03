package bpexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A run's transcript is kept outside its directory under the foreman session,
// restored into the next run's home with the harness id in resume_session, a
// session that was never captured is a fresh start, and merged requirements'
// sessions are swept (D-230).
func TestSessionsCaptureRestoreSweep(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := &Sessions{Dir: filepath.Join(root, "store")}
	run1, run2 := filepath.Join(root, "run1"), filepath.Join(root, "run2")
	writeFile(t, filepath.Join(run1, "stdout.log"), `{"type":"system","subtype":"init","session_id":"abc-123"}`+"\n")
	writeFile(t, filepath.Join(run1, "home", ".claude", "projects", "proj-x", "abc-123.jsonl"), "transcript\n")

	if ok, err := s.Restore(run2, "R-1", "R-1-s1", "", "opus"); ok || err != nil {
		t.Fatalf("restore before any capture: %v %v, want a fresh start", ok, err)
	}
	if err := s.Capture(run1, "R-1", "R-1-s1", "opus"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(run2, resumeFile), "stale")
	if ok, err := s.Restore(run2, "R-1", "R-1-s2", "", "opus"); ok || err != nil {
		t.Fatalf("another session restored: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(run2, resumeFile)); err == nil {
		t.Error("a stale resume_session survived a fresh start")
	}
	ok, err := s.Restore(run2, "R-1", "R-1-s1", "", "opus")
	if err != nil || !ok {
		t.Fatalf("restore: %v %v", ok, err)
	}
	if id, _ := os.ReadFile(filepath.Join(run2, resumeFile)); strings.TrimSpace(string(id)) != "abc-123" {
		t.Errorf("resume_session %q", id)
	}
	if body, _ := os.ReadFile(filepath.Join(run2, "home", ".claude", "projects", "proj-x", "abc-123.jsonl")); string(body) != "transcript\n" {
		t.Errorf("restored transcript %q", body)
	}
	var nilStore *Sessions
	if ok, err := nilStore.Restore(run2, "R-1", "R-1-s1", "", "opus"); ok || err != nil || nilStore.Capture(run1, "R-1", "R-1-s1", "opus") != nil {
		t.Error("a nil store must do nothing")
	}
	if err := s.Sweep(func(id string) bool { return id != "R-1" }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "R-1")); err == nil {
		t.Error("the merged requirement's sessions were not swept")
	}
}

// A stored session is continued only by a run of the same model: the prompt
// cache is per model, so a coder (sonnet) resuming the author's (opus)
// conversation would rewrite all of it into its cache. A different model, or a
// record that does not say which model ran, starts fresh and leaves no
// resume_session behind (D-273).
func TestSessionResumeSameModelOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := &Sessions{Dir: filepath.Join(root, "store")}
	run1 := filepath.Join(root, "run1")
	writeFile(t, filepath.Join(run1, "stdout.log"), `{"type":"system","subtype":"init","session_id":"abc-123"}`+"\n")
	writeFile(t, filepath.Join(run1, "home", ".claude", "projects", "p", "abc-123.jsonl"), "transcript\n")
	if err := s.Capture(run1, "R-1", "R-1-s1", "opus"); err != nil {
		t.Fatal(err)
	}
	run2 := filepath.Join(root, "run2")
	writeFile(t, filepath.Join(run2, resumeFile), "stale")
	if ok, err := s.Restore(run2, "R-1", "R-1-s1", "", "sonnet"); ok || err != nil {
		t.Fatalf("another model restored the session: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(run2, resumeFile)); err == nil {
		t.Error("resume_session left for a run of another model")
	}
	if _, err := os.Stat(filepath.Join(run2, "home", ".claude", "projects", "p", "abc-123.jsonl")); err == nil {
		t.Error("the transcript was copied for a run of another model")
	}
	run3 := filepath.Join(root, "run3")
	if ok, err := s.Restore(run3, "R-1", "R-1-s1", "", "opus"); !ok || err != nil {
		t.Fatalf("the same model did not resume: %v %v", ok, err)
	}
	if id, _ := os.ReadFile(filepath.Join(run3, resumeFile)); strings.TrimSpace(string(id)) != "abc-123" {
		t.Errorf("resume_session %q", id)
	}
	// A record from before models were kept: unknown, so no resume.
	s.Forget("R-1", "R-1-s1", "opus")
	writeFile(t, filepath.Join(s.Dir, "R-1", "R-1-s1.json"), `{"harness":"abc-123","project":"p"}`)
	if ok, err := s.Restore(filepath.Join(root, "run4"), "R-1", "R-1-s1", "", "opus"); ok || err != nil {
		t.Errorf("a record without a model resumed: %v %v", ok, err)
	}
}

// The waiver of a coder result is matched to the failed L0 commands the way
// the result check names them; a passing or unavailable L0 state fails nothing.
func TestL0FactsWaiver(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "l0-check.state"), `{"pass":false,"failed":["go vet","golangci-lint"]}`)
	writeFile(t, filepath.Join(dir, "result.json"), `{"l0_waiver":"Go Vet trips on generated code"}`)
	failed, w := l0Facts(dir)
	if len(failed) != 2 || w == nil || len(w.Commands) != 1 || w.Commands[0] != "go vet" || w.Reason == "" {
		t.Fatalf("failed %v waiver %+v", failed, w)
	}
	writeFile(t, filepath.Join(dir, "l0-check.state"), `{"pass":false,"unavailable":"no foreman","failed":["go vet"]}`)
	if failed, _ := l0Facts(dir); len(failed) != 0 {
		t.Errorf("an unavailable L0 reported failures %v", failed)
	}
}

// claude finds a transcript by the encoded working directory: a restored one
// goes under the new directory's name, whatever it was captured under, and a
// run that was resumed and lost its conversation is told apart from other failures.
func TestSessionsRestoreUnderNewWorkDirAndLostResume(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	run1, run2 := filepath.Join(root, "run1"), filepath.Join(root, "run2")
	proj := filepath.Join(run1, "home", ".claude", "projects", "old-dir")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(proj, "abc-123.jsonl"), []byte("transcript\n"), 0o600)
	os.WriteFile(filepath.Join(run1, "stdout.log"), []byte(`{"type":"system","subtype":"init","session_id":"abc-123"}`+"\n"), 0o600)
	s := &Sessions{Dir: filepath.Join(root, "store")}
	if err := s.Capture(run1, "R-1", "R-1-s1", "opus"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Restore(run2, "R-1", "R-1-s1", "/data/sessions/R-1.x", "opus"); !ok || err != nil {
		t.Fatalf("restore: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(run2, "home", ".claude", "projects", "-data-sessions-R-1-x", "abc-123.jsonl")); err != nil {
		t.Errorf("transcript not under the encoded new directory: %v", err)
	}
	if resumeLost(run2) {
		t.Error("a run without output was judged lost")
	}
	os.WriteFile(filepath.Join(run2, "stderr.log"), []byte("No conversation found with session ID: abc-123\n"), 0o600)
	if !resumeLost(run2) {
		t.Error("a resumed run that lost its conversation was not recognised")
	}
	s.Forget("R-1", "R-1-s1", "opus")
	if ok, _ := s.Restore(filepath.Join(root, "run3"), "R-1", "R-1-s1", "", "opus"); ok {
		t.Error("a forgotten session was restored")
	}
	fresh := filepath.Join(root, "run4")
	os.MkdirAll(fresh, 0o700)
	os.WriteFile(filepath.Join(fresh, "stderr.log"), []byte("No conversation found with session ID: x\n"), 0o600)
	if resumeLost(fresh) {
		t.Error("a fresh run (no resume_session) cannot have lost a resume")
	}
}

// Tool output that happens to say "No conversation found" is not the CLI
// losing its conversation: a good run stays a good run, while the CLI's own
// error result is recognised (D-233).
func TestResumeLostIgnoresToolOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, resumeFile), "abc-123\n")
	writeFile(t, filepath.Join(dir, "stdout.log"),
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"grep: No conversation found in the docs"}]}}`+"\n"+
			`{"type":"result","subtype":"success","is_error":false,"result":"done: No conversation found is handled"}`+"\n")
	if resumeLost(dir) {
		t.Error("tool output and a good result were taken for a lost resume")
	}
	writeFile(t, filepath.Join(dir, "stdout.log"),
		`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["No conversation found with session ID: abc-123"]}`+"\n")
	if !resumeLost(dir) {
		t.Error("the CLI's own error result was not recognised")
	}
}

// Each session keeps its latest transcript and no more: the author's and the
// coder's both survive (D-247), while a session's older transcripts are dropped (D-233).
func TestSessionsKeepOnlyLatestTranscript(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := &Sessions{Dir: filepath.Join(root, "store")}
	capture := func(id, session string) {
		t.Helper()
		run := filepath.Join(root, "run"+id)
		writeFile(t, filepath.Join(run, "stdout.log"), `{"type":"system","subtype":"init","session_id":"`+id+`"}`+"\n")
		writeFile(t, filepath.Join(run, "home", ".claude", "projects", "p", id+".jsonl"), "t"+id)
		if err := s.Capture(run, "R-1", session, "opus"); err != nil {
			t.Fatal(err)
		}
	}
	capture("aaa", "R-1-s1") // the author
	capture("bbb", "R-1-s2") // the coder
	capture("ccc", "R-1-s1") // the author again, after a plan round
	left, _ := filepath.Glob(filepath.Join(s.Dir, "R-1", "*.jsonl"))
	got := map[string]bool{}
	for _, f := range left {
		got[filepath.Base(f)] = true
	}
	if len(got) != 2 || !got["bbb.jsonl"] || !got["ccc.jsonl"] {
		t.Errorf("transcripts kept %v, want bbb.jsonl (coder) and ccc.jsonl (author)", left)
	}
}
