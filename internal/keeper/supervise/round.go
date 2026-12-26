package supervise

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// StallAfter is how long the keeper may go without finishing a round before
// `foreman status` calls it stalled (D-628): well over the slowest ordinary
// round (tick 5s, container watch every minute, image prune calls of 2m).
const StallAfter = 10 * time.Minute

// roundEvery limits rewrites of the round record on an idle keeper (D-488).
const roundEvery = time.Minute

// Round is the keeper's progress record, read by `foreman status` in another
// process: when the last round ended (zero: none yet) and by when the next one
// is to be expected.
type Round struct {
	At  time.Time `json:"at"`
	Due time.Time `json:"due"`
}

func roundPath(home string) string { return filepath.Join(home, "run", "keeper-round.json") }

// ReadRound returns the round record of home; false when there is none (no
// keeper of this version has run).
func ReadRound(home string) (Round, bool) {
	raw, err := os.ReadFile(roundPath(home))
	var r Round
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Due.IsZero() {
		return Round{}, false
	}
	return r, true
}

func writeRound(home string, r Round) {
	if home != "" {
		writeJSONIfChanged(roundPath(home), r)
	}
}

// RoundStarting gives a starting keeper StallAfter to finish its first round.
func RoundStarting(home string, now time.Time) {
	r, _ := ReadRound(home)
	r.Due = now.Add(StallAfter)
	writeRound(home, r)
}

// RoundDone records that a round ended at now.
func RoundDone(home string, now time.Time) {
	if r, ok := ReadRound(home); ok && r.Due.Equal(r.At.Add(StallAfter)) && now.Sub(r.At) < roundEvery {
		return
	}
	writeRound(home, Round{At: now, Due: now.Add(StallAfter)})
}

// Long allows the running round limit more, for work that blocks it on purpose
// (a deploy, restart or image upgrade); done ends the allowance.
func Long(home string, clk clock.Clock, limit time.Duration) (done func()) {
	r, _ := ReadRound(home)
	if due := clk.Now().Add(limit + StallAfter); due.After(r.Due) {
		r.Due = due
		writeRound(home, r)
	}
	return func() {
		r, _ := ReadRound(home)
		r.Due = clk.Now().Add(StallAfter)
		writeRound(home, r)
	}
}
