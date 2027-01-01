package peek

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Round is the keeper's progress record (supervise.Round): when its last round
// ended (zero: none yet) and by when the next one is expected.
type Round struct {
	At  time.Time `json:"at"`
	Due time.Time `json:"due"`
}

// ReadRound reads run/keeper-round.json; false when it is missing, unreadable
// or says no due time.
func ReadRound(home string) (Round, bool) {
	raw, err := os.ReadFile(filepath.Join(home, "run", "keeper-round.json"))
	var r Round
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Due.IsZero() {
		return Round{}, false
	}
	return r, true
}
