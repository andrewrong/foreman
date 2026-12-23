package sched

import (
	"encoding/json"
	"strings"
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

// D-586: the model ids of a run are stored next to its tokens; a run whose
// stream named none keeps the old shape (no key).
func TestRunUsageJsonRecordsModels(t *testing.T) {
	v, err := rw.UsageJSON(model.Usage{Known: true, Input: 1, Models: "claude-haiku-4-5,claude-opus-4-7"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Models []string }
	if err := json.Unmarshal([]byte(v.(string)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 2 || got.Models[0] != "claude-haiku-4-5" || got.Models[1] != "claude-opus-4-7" {
		t.Errorf("models %v in %s", got.Models, v)
	}
	v, _ = rw.UsageJSON(model.Usage{Known: true, Input: 1})
	if strings.Contains(v.(string), "models") {
		t.Errorf("no models named, yet %s", v)
	}
}
