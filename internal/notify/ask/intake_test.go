package ask

import (
	"strings"
	"testing"
)

// The two intake buttons carry the Run id only, fit Telegram's 64 bytes for
// any Run id, and are told apart from an ask's buttons by their prefix.
func TestIntakeCallbackRoundTrip(t *testing.T) {
	for _, action := range []string{IntakeSubmit, IntakeContinue} {
		data := IntakeCallbackData(action, "r1z")
		got, run, ok := ParseIntakeCallback(data)
		if !ok || got != action || run != "r1z" {
			t.Errorf("%s: %q %q %v", action, got, run, ok)
		}
		if len(IntakeCallbackData(action, strings.Repeat("z", 20))) > MaxCallbackData {
			t.Errorf("%s: callback data too long for a 20-character run id", action)
		}
		if strings.HasPrefix(data, CallbackPrefix()) {
			t.Errorf("%q would be routed to the ask answerer", data)
		}
	}
	for _, bad := range []string{"", "ask|Q-p-1|drop", "intake|", "intake|submit|", "intake|frobnicate|r1", "intake|submit"} {
		if _, _, ok := ParseIntakeCallback(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}
