package bpexec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// l0Facts reads what the coder's run left about the L0 script: the commands
// that failed in its last run (l0-check.state) and the waiver the result
// signed (result.json l0_waiver). The waiver names the failed commands it
// covers by their name in its reason, as the result check does (D-224 3); the
// machine (B20) then accepts the result only when every failure is covered.
func l0Facts(runDir string) (failed []string, w *blueprint.Waiver) {
	var st struct {
		Pass        bool     `json:"pass"`
		Unavailable string   `json:"unavailable"`
		Failed      []string `json:"failed"`
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "l0-check.state")); err == nil && json.Unmarshal(raw, &st) == nil &&
		!st.Pass && st.Unavailable == "" {
		failed = st.Failed
	}
	var res struct {
		L0Waiver string `json:"l0_waiver"`
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "result.json")); err == nil {
		_ = json.Unmarshal(raw, &res)
	}
	reason := strings.TrimSpace(res.L0Waiver)
	if reason == "" {
		return failed, nil
	}
	w = &blueprint.Waiver{Reason: reason}
	low := strings.ToLower(reason)
	for _, c := range failed {
		if strings.Contains(low, strings.ToLower(c)) {
			w.Commands = append(w.Commands, c)
		}
	}
	return failed, w
}
