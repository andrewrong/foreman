package claude

import (
	"os"
	"testing"
)

// test:claude-statusline-parse (D-521 1): the statusLine JSON claude pipes to
// the command yields one reading per rate-limit window; without rate_limits
// (API-key auth, first prompt) there is nothing to forward.
func TestClaudeStatuslineParse(t *testing.T) {
	raw, err := os.ReadFile("testdata/statusline.json")
	if err != nil {
		t.Fatal(err)
	}
	got := ParseStatusLine(raw)
	if len(got) != 2 || got[0] != (StatusWindow{Window: "5h", UsedPct: 23.4, ResetsAt: 1800003000}) ||
		got[1] != (StatusWindow{Window: "7d", UsedPct: 41, ResetsAt: 1800500000}) {
		t.Fatalf("got %+v", got)
	}
	for _, in := range []string{`{"model":{}}`, `{"rate_limits":{}}`, `not json`, ``, `{"rate_limits":{"five_hour":{"resets_at":5}}}`} {
		if got := ParseStatusLine([]byte(in)); len(got) != 0 {
			t.Fatalf("%q parsed to %+v", in, got)
		}
	}
}
