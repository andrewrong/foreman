package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
)

// A result counts as delivered only when the file passes the session's own
// result check and the stream's last turn has ended (D-689).
func TestDeliveredNeedsEndedTurnAndValidResult(t *testing.T) {
	const (
		init_     = `{"type":"system","subtype":"init","session_id":"s1"}` + "\n"
		assistant = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"render &","run_in_background":true}}]}}` + "\n"
		user      = `{"type":"user","message":{"content":[{"type":"tool_result","content":"running in background"}]}}` + "\n"
		done      = `{"type":"result","subtype":"success","num_turns":3,"result":"done"}` + "\n"
		progress  = `{"type":"system","subtype":"task_progress"}` + "\n"
		valid     = `{"schema_version":1,"run_id":"r1","role":"reviewer","status":"ok","summary":"fine","verdict":"approve","findings":[]}`
	)
	turn := init_ + assistant + user + done
	for name, c := range map[string]struct {
		stream, result string
		want           bool
	}{
		"delivered":                        {turn, valid, true},
		"background output after the turn": {turn + progress, valid, true},
		"turn still running":               {init_ + assistant + user, valid, false},
		"a new turn after the background":  {turn + init_, valid, false},
		"the model writes again":           {turn + assistant, valid, false},
		"waiting, no result written yet":   {turn, "", false},
		"result the check refuses":         {turn, `{"schema_version":1}`, false},
		"result of another run":            {turn, `{"schema_version":1,"run_id":"r0","role":"reviewer","status":"ok","summary":"x","verdict":"approve","findings":[]}`, false},
		"no stream":                        {"", valid, false},
	} {
		dir := t.TempDir()
		for file, body := range map[string]string{"stdout.log": c.stream, "result.json": c.result} {
			if body != "" {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := Delivered(dir, api.ResultContext{RunID: "r1", Role: api.RoleReviewer}); got != c.want {
			t.Errorf("%s: delivered %v, want %v", name, got, c.want)
		}
	}
}
