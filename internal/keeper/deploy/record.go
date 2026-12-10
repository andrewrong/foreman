package deploy

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// Record is one line of <service dir>/deploy.jsonl.
type Record struct {
	Time    time.Time `json:"time"`
	Service string    `json:"service"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Result  string    `json:"result"`
	Detail  string    `json:"detail,omitempty"`
	Seconds float64   `json:"seconds"`
}

// MaxRecordFile is the size at which deploy.jsonl rotates.
const MaxRecordFile = 1 << 20

func recordPath(s *services.Service) string { return filepath.Join(s.Dir, "deploy.jsonl") }

// record appends one line for a deploy that began at start.
func record(s *services.Service, r Result, start, end time.Time) {
	_ = os.MkdirAll(s.Dir, 0o700)
	_ = supervise.RotateFile(recordPath(s), MaxRecordFile)
	f, err := os.OpenFile(recordPath(s), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	line, _ := json.Marshal(Record{Time: end.UTC(), Service: s.Name, From: r.From, To: r.To, Result: r.Result, Detail: r.Detail,
		Seconds: end.Sub(start).Seconds()})
	_, _ = f.Write(append(line, '\n'))
}

// openHistory creates an empty deploy.jsonl so that status can tell a first
// deploy that is switching from a service that never had a record (D-369).
func openHistory(s *services.Service) {
	if f, err := os.OpenFile(recordPath(s), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		f.Close()
	}
}

// Records reads the deploy history of s, oldest first.
func Records(s *services.Service) []Record {
	f, err := os.Open(recordPath(s))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Record
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

// deploysSince counts the deployments recorded after t.
func deploysSince(s *services.Service, t time.Time) int {
	n := 0
	for _, r := range Records(s) {
		if r.Time.After(t) {
			n++
		}
	}
	return n
}
