package claude

import (
	"os"
	"testing"
)

// test:claude-statusline-parse (D-521 1): the real (claude 2.1.352) shape of the statusLine JSON claude pipes to
// the command yields one reading per rate-limit window; without rate_limits
// (API-key auth, first prompt) there is nothing to forward.
func TestClaudeStatuslineParse(t *testing.T) {
	raw, err := os.ReadFile("testdata/statusline.json")
	if err != nil {
		t.Fatal(err)
	}
	got := ParseStatusLine(raw)
	if len(got) != 2 || got[0] != (StatusWindow{Window: "5h", UsedPct: 27, ResetsAt: 1797601200}) ||
		got[1] != (StatusWindow{Window: "7d", UsedPct: 48, ResetsAt: 1797908400}) {
		t.Fatalf("got %+v", got)
	}
	// Before the session's first model call claude sends no rate_limits.
	first, err := os.ReadFile("testdata/statusline_first_prompt.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := ParseStatusLine(first); len(got) != 0 {
		t.Fatalf("first prompt parsed to %+v", got)
	}
	for _, in := range []string{`{"model":{}}`, `{"rate_limits":{}}`, `not json`, ``, `{"rate_limits":{"five_hour":{"resets_at":5}}}`} {
		if got := ParseStatusLine([]byte(in)); len(got) != 0 {
			t.Fatalf("%q parsed to %+v", in, got)
		}
	}
}
