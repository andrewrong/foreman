package failure

import (
	"strings"
	"testing"
)

// D-371: the notice asks the owner to act exactly when the fix requirement
// cannot move on its own. The e2e tests drive the filed and dropped cases; a
// held one cannot be set up there without writing hold outside state (C-01).
func TestBaseRedNoticeAsksTheOwnerWhenTheFixCannotMove(t *testing.T) {
	for hold, want := range map[string]bool{"": false, "foreman": false, "owner": true, "parked": true} {
		got := baseFix{id: "R-p-1", hold: hold}.owner()
		if strings.HasPrefix(got, "需要你处理") != want {
			t.Errorf("hold %q: %q, want the owner asked = %v", hold, got, want)
		}
	}
	if got := (baseFix{}).owner(); !strings.HasPrefix(got, "需要你处理") {
		t.Errorf("no fix requirement: %q, want the owner asked", got)
	}
}
