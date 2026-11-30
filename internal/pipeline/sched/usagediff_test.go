package sched

import (
	"encoding/json"
	"strings"
	"testing"

	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:review-usage-records-diff-size (D-162): a reviewer Run's usage records
// the size of the diff in its packet and whether it was cut, next to the cache
// writes, so cost can be compared with diff size; other Runs carry no such keys.
func TestReviewUsageRecordsDiffSize(t *testing.T) {
	v, err := rw.UsageJSON(model.Usage{Known: true, CacheWrite: 36000, DiffBytes: 40960, DiffCut: true})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(v.(string)), &got); err != nil {
		t.Fatal(err)
	}
	if got["diff_bytes"] != float64(40960) || got["diff_truncated"] != true || got["cache_creation_tokens"] != float64(36000) {
		t.Errorf("usage = %v", got)
	}
	v, _ = rw.UsageJSON(model.Usage{Known: true, CacheWrite: 1})
	if s := v.(string); strings.Contains(s, "diff_") {
		t.Errorf("a Run without a packet carries diff keys: %s", s)
	}
}
