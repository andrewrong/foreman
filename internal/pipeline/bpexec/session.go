package bpexec

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// resumeFile is the run directory file that tells the model stage which
// harness session to continue (read by stage/context, D-230).
const resumeFile = "resume_session"

// Sessions keeps the harness transcript of each requirement's coder session
// outside the run directory (which is removed when the run ends), so a later
// run of the same session line can continue it: repair round 1, max_turns
// continue and a restart (D-230). Dir is <store>/<requirement>/; a nil
// *Sessions turns resume off.
type Sessions struct {
	Dir string
}

// record maps a foreman session id to the harness's.
type record struct {
	Harness string `json:"harness"` // the harness's session id (the init event)
	Project string `json:"project"` // the transcript's project directory name under ~/.claude/projects
}

// recordPath is the record of foreman session `session` as run by `model`. The
// author and the coder can share one foreman session id but run different
// models; each keeps its own record, so one never continues (or overwrites) the
// other's conversation (D-273). A record without a model in its name (written
// before D-273) is never read: its model is unknown.
func (s *Sessions) recordPath(reqID, session, model string) string {
	tag := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, model)
	return filepath.Join(s.Dir, reqID, session+"@"+tag+".json")
}

// Capture records the harness session the run in runDir ran as foreman session
// `session`, and keeps its transcript. A run without a readable init event or
// transcript records nothing, so the next run starts fresh.
func (s *Sessions) Capture(runDir, reqID, session, model string) error {
	if s == nil || session == "" {
		return nil
	}
	id := initSession(filepath.Join(runDir, "stdout.log"))
	if id == "" {
		return nil
	}
	hits, _ := filepath.Glob(filepath.Join(runDir, "home", ".claude", "projects", "*", id+".jsonl"))
	if len(hits) == 0 {
		return nil
	}
	body, err := os.ReadFile(hits[0])
	if err != nil {
		return err
	}
	dir := filepath.Join(s.Dir, reqID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), body, 0o600); err != nil {
		return err
	}
	raw, _ := json.Marshal(record{Harness: id, Project: filepath.Base(filepath.Dir(hits[0]))})
	if err := os.WriteFile(s.recordPath(reqID, session, model), raw, 0o600); err != nil {
		return err
	}
	// A transcript no session record points to is dropped: the author's and the
	// coder's sessions each keep the one their next resume continues (D-247).
	keep := map[string]bool{}
	recs, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range recs {
		var r record
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &r) == nil {
			keep[r.Harness] = true
		}
	}
	old, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	for _, f := range old {
		if !keep[strings.TrimSuffix(filepath.Base(f), ".jsonl")] {
			_ = os.Remove(f)
		}
	}
	return nil
}

// NewSessions is the store under dir, or nil (no session resume) when on is false.
func NewSessions(dir string, on bool) *Sessions {
	if !on {
		return nil
	}
	return &Sessions{Dir: dir}
}

// projectDir is the directory name claude keeps a working directory's
// transcripts under: every character that is not a letter or digit becomes "-".
func projectDir(workDir string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, workDir)
}

// Forget drops the record of a foreman session whose resume failed, so the
// next run of it starts fresh.
func (s *Sessions) Forget(reqID, session, model string) {
	if s != nil && session != "" {
		_ = os.Remove(s.recordPath(reqID, session, model))
	}
}

// Restore prepares runDir to continue foreman session `session`: the
// transcript goes into the session's home and the harness id into resumeFile.
// claude finds a transcript by the encoded working directory, so with a
// workDir the transcript is placed under that one (the directory may have
// changed since Capture); without, under the one it was captured in.
// Only a run of the model the session ran with continues it: the prompt cache
// is per model, so another model would rewrite the whole conversation into its
// cache (D-273); records are kept per model (recordPath).
// It reports whether a session was restored; a missing record (including one
// of another model) or transcript is not an error, the run starts fresh (and
// any stale resumeFile is removed).
func (s *Sessions) Restore(runDir, reqID, session, workDir, model string) (bool, error) {
	_ = os.Remove(filepath.Join(runDir, resumeFile))
	if s == nil || session == "" {
		return false, nil
	}
	raw, err := os.ReadFile(s.recordPath(reqID, session, model))
	if err != nil {
		return false, nil
	}
	var rec record
	if json.Unmarshal(raw, &rec) != nil || rec.Harness == "" || rec.Project == "" {
		return false, nil
	}
	body, err := os.ReadFile(filepath.Join(s.Dir, reqID, rec.Harness+".jsonl"))
	if err != nil {
		return false, nil
	}
	proj := rec.Project
	if workDir != "" {
		proj = projectDir(workDir)
	}
	dst := filepath.Join(runDir, "home", ".claude", "projects", proj)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return false, err
	}
	if err := os.WriteFile(filepath.Join(dst, rec.Harness+".jsonl"), body, 0o600); err != nil {
		return false, err
	}
	return true, os.WriteFile(filepath.Join(runDir, resumeFile), []byte(rec.Harness), 0o600)
}

// Sweep removes the sessions of requirements for which keep is false
// (merged, dropped or gone).
func (s *Sessions) Sweep(keep func(reqID string) bool) error {
	if s == nil {
		return nil
	}
	ents, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() && !keep(e.Name()) {
			if err := os.RemoveAll(filepath.Join(s.Dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// initSession reads the session id of the init event of a stream-json log.
func initSession(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for n := 0; sc.Scan() && n < 50; n++ {
		line := sc.Bytes()
		if !strings.Contains(string(line), `"init"`) {
			continue
		}
		var l struct {
			Type, Subtype string
			SessionID     string `json:"session_id"`
		}
		if json.Unmarshal(line, &l) == nil && l.Type == "system" && l.Subtype == "init" {
			return l.SessionID
		}
	}
	return ""
}

// noConversation is what claude says of a --resume id it has no transcript for.
const noConversation = "No conversation found"

// resumeLost reports whether the run was started with resumeFile and the
// harness said it has no such conversation. Only the CLI's own words count:
// its stderr, and an error result event of its stream. The text inside tool
// output (a file the coder printed, say) is in other events and never counts.
func resumeLost(runDir string) bool {
	if _, err := os.Stat(filepath.Join(runDir, resumeFile)); err != nil {
		return false
	}
	if b, err := os.ReadFile(filepath.Join(runDir, "stderr.log")); err == nil && strings.Contains(string(b), noConversation) {
		return true
	}
	b, err := os.ReadFile(filepath.Join(runDir, "stdout.log"))
	if err != nil {
		return false
	}
	for _, line := range bytes.Split(b, []byte("\n")) {
		var ev struct {
			Type    string   `json:"type"`
			IsError bool     `json:"is_error"`
			Errors  []string `json:"errors"`
			Result  string   `json:"result"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Type != "result" || !ev.IsError {
			continue
		}
		if strings.Contains(ev.Result, noConversation) || slices.ContainsFunc(ev.Errors, func(m string) bool { return strings.Contains(m, noConversation) }) {
			return true
		}
	}
	return false
}

// sessionRepo is the requirement's session repository, the coder's working
// directory ("" if unknown).
func (e *Exec) sessionRepo(ctx context.Context, id string) string {
	var repo sql.NullString
	if e.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT session_repo FROM requirements WHERE id = ?`, id).Scan(&repo)
	}) != nil {
		return ""
	}
	return repo.String
}
