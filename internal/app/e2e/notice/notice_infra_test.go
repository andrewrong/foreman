package notice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestOwnerNoticeSharedFailureIsForemanProblem (D-382): a second, unrelated
// requirement fails its check with the signature another requirement is already
// handed off on. The Telegram text says it is foreman's problem for the main
// window, that the owner does nothing, and never offers retry or drop; the
// first requirement's own notice still tells him what to click.
func TestOwnerNoticeSharedFailureIsForemanProblem(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	ctx := context.Background()
	const other, sig = "R-foreman-sandbox-904", "2ad949909eb18450"
	SqlExec(t, r.a, `UPDATE requirements SET bp = json_set(bp, '$.signatures', json('["`+sig+`"]')) WHERE id = '`+sampleReq+`'`)
	req := model.Requirement{ID: other, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + other, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "other change", Goal: "another goal", Change: []string{"other.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When X the system shall Y", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, r.a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds, m.SessionIDs, m.Signatures = blueprint.Checking, req.Branch, 1, []string{other + "-s1"}, []string{sig}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	SqlExec(t, r.a, `UPDATE requirements SET bp = '`+string(raw)+`' WHERE id = '`+other+`'`)
	if _, err := r.a.Sched.Drafts().Blueprint().Apply(ctx, other, blueprint.Event{Name: "check_fail", Signature: sig, Detail: "mise ERROR Failed to install tools: node"}); err != nil {
		t.Fatal(err)
	}
	// D-456: a shared-signature foreman fault goes to main_notes; the owner hears of it only through the 2h escalation.
	var pushed []TelegramMsg
	for _, d := range []time.Duration{5 * time.Second, 2 * time.Hour} {
		got := r.tick(d)
		if d >= time.Hour {
			pushed = append(pushed, got...)
			continue
		}
		for _, m := range got {
			if strings.HasPrefix(m.Text, other+" ") {
				t.Errorf("the owner was told of a foreman fault at hand-off time:\n%s", m.Text)
			}
		}
	}
	var infra, own string
	n := 0
	for _, m := range pushed {
		switch {
		case strings.HasPrefix(m.Text, other+" "):
			infra, n = m.Text, n+1
		case strings.HasPrefix(m.Text, sampleReq+" "):
			own = m.Text
		}
	}
	if n != 1 || !strings.Contains(infra, "仍无人处理") || !strings.Contains(infra, "foreman continue "+other) {
		t.Errorf("want exactly one escalation line for %s, got %d:\n%s", other, n, infra)
	}
	if !strings.Contains(own, "\n你要做的：") || !strings.Contains(own, "交给"+"foreman-sandbox 窗口") {
		t.Errorf("the first requirement's escalation does not say which window had it (D-454):\n%s", own)
	}
}
