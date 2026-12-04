package e2e

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// TestBlueprintCoderContextCarriesAcceptance: the coder's context.md of a
// blueprint requirement lists every acceptance item under "Current step" with its
// EARS text and verify line (D-288). Before, only the checking and reviewing
// pseudo steps carried them, so the first live coder (R-optdesk-85) saw an empty
// "Acceptance:" and wrote "Step listed no acceptance; used the requirement A1-A3".
func TestBlueprintCoderContextCarriesAcceptance(t *testing.T) {
	t.Parallel()
	f, a, clk := blueprintWorld(t)
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 120, "done", collectContexts(f, contexts))
	var coder string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &coder)
	step := Sections(contexts[coder])["Current step "+ReqID+"/S1"]
	for _, want := range []string{
		"- A1: When Sum(1,2) is called the system shall return 3",
		"verify (test): go test ./...",
	} {
		if !strings.Contains(step, want) {
			t.Errorf("coder's Current step section lacks %q:\n%s", want, step)
		}
	}
}
