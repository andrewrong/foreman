package sched

import (
	"encoding/json"
	"testing"

	_ "modernc.org/sqlite"

	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-091: unknown usage is NULL in runs.usage, known usage carries turns and
// cost next to the tokens.
func TestRunUsageUnknownIsNullNotZero(t *testing.T) {
	if v, err := rw.UsageJSON(model.Usage{}); err != nil || v != nil {
		t.Errorf("unknown usage = %v, %v; want nil", v, err)
	}
	v, err := rw.UsageJSON(model.Usage{Known: true, Input: 5, Output: 7, Turns: 3, CostUSD: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]float64
	if err := json.Unmarshal([]byte(v.(string)), &got); err != nil {
		t.Fatal(err)
	}
	if got["input_tokens"] != 5 || got["output_tokens"] != 7 || got["turns"] != 3 || got["cost_usd"] != 0.5 {
		t.Errorf("usage json %v", got)
	}
}
