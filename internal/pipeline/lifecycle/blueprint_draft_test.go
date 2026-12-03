package lifecycle

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

type sentReplies struct{ got []IntakeReply }

func (s *sentReplies) Reply(_ context.Context, r IntakeReply) error {
	s.got = append(s.got, r)
	return nil
}

// D-223 9: a draft the model calls ready but that breaks the split criteria
// reaches the owner as a refusal naming each rule and its measured numbers, and
// carries no submit button (no RunID).
func TestBlueprintInvalidDraftRejectedTelegram(t *testing.T) {
	d := model.Draft{SchemaVersion: 1, ReqID: "R-p-1", Size: model.SizeS, Ready: true,
		Kind: "behavior", Layers: []string{"data", "api", "page"}, EstLines: 950,
		Spec:       model.Spec{Title: "t", Goal: "g", Change: []string{"c"}},
		SingleStep: &model.SingleStep{Goal: "g", Acceptance: []string{"A1"}, Touches: []string{"state"}}}
	for i := 1; i <= 11; i++ {
		d.Spec.Outcome = append(d.Spec.Outcome, model.Acceptance{ID: fmt.Sprintf("A%d", i), EARS: "系统应当记录每次转移",
			Verify: model.VerifyTest, VerifyDetail: "go test runs TestLog", SandboxOK: true})
	}
	problems, _, _ := validate.Draft(d)
	out := &model.IntakeOut{Draft: &d, Reply: "草稿好了。", Problems: problems}
	var tg sentReplies
	ev := model.Event{Intake: out}
	if err := (&Drafts{}).Finish(context.Background(), "run-1", Draft{ReqID: "R-p-1", AppliedRun: "run-1"}, ev, &tg); err != nil {
		t.Fatal(err)
	}
	if len(tg.got) != 1 || tg.got[0].RunID != "" {
		t.Fatalf("replies %+v, want one without a submit run", tg.got)
	}
	for _, want := range []string{"草稿未通过检查", "验收项 11 > 8", "层数 3 > 2", "估计行数 950 > 800"} {
		if !strings.Contains(tg.got[0].Text, want) {
			t.Errorf("reply lacks %q:\n%s", want, tg.got[0].Text)
		}
	}
}
