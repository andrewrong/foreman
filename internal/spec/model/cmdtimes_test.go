package model

import (
	"fmt"
	"strings"
	"testing"
)

// test:cmd-times-slowest-bounded (D-541 3): the stored form keeps the slowest
// entries only, with start offsets from the earliest command, labels cut to a bound.
func TestCmdTimesSlowestBounded(t *testing.T) {
	var jsonl strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&jsonl, `{"p":"l0","l":"cmd%d %s","s":%d,"d":%d,"x":0}`+"\n", i, strings.Repeat("x", 500), 1_000_000+int64(i)*1000, int64(i)*10)
	}
	got := ParseCmdTimes(SlowestCmdTimes(jsonl.String(), 10))
	if len(got) != 10 {
		t.Fatalf("kept %d entries, want 10", len(got))
	}
	if got[0].DurMS != 290 || got[9].DurMS != 200 {
		t.Errorf("durations %d..%d, want 290 down to 200", got[0].DurMS, got[9].DurMS)
	}
	if got[0].StartMS != 29_000 {
		t.Errorf("offset %dms, want 29000 from the earliest start", got[0].StartMS)
	}
	if len([]rune(got[0].Label)) > MaxCmdLabel {
		t.Errorf("label has %d runes, want at most %d", len([]rune(got[0].Label)), MaxCmdLabel)
	}
	if ParseCmdTimes("") != nil || ParseCmdTimes("not json") != nil {
		t.Error("unparseable input must give no entries")
	}
}
