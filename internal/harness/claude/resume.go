package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
)

// priorCost is the cost the CLI restores when it resumes session in runDir: the
// total of the last cost-state entry of the transcript (D-641), from which its
// result line's total_cost_usd then counts on. 0 when there is none.
func priorCost(runDir, session string) float64 {
	hits, _ := filepath.Glob(filepath.Join(runDir, "home", ".claude", "projects", "*", session+".jsonl"))
	if len(hits) == 0 {
		return 0
	}
	f, err := os.Open(hits[0])
	if err != nil {
		return 0
	}
	defer f.Close()
	var total float64
	r := bufio.NewReader(f) // transcript lines have no length limit
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"cost-state"`)) {
			var e struct {
				Type  string  `json:"type"`
				Total float64 `json:"totalCostUSD"`
			}
			if json.Unmarshal(line, &e) == nil && e.Type == "cost-state" {
				total = e.Total
			}
		}
		if err != nil {
			return total
		}
	}
}
