package bpapply

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:blueprint-allow-mark-question-two-answers (D-709, B122, B123, B126): the
// question holds the requirement with two answers; "fake" checks again, "real"
// sends the coder back with the lines to remove.
func TestBlueprintAllowMarkQuestionTwoAnswers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for answer, state := range map[string]string{OptionMarkOK: blueprint.Checking, OptionMarkReal: blueprint.Queued} {
		e := newBPEnv(t)
		e.req("R-p-3", "")
		e.toCoding("R-p-3")
		for _, ev := range []blueprint.Event{{Name: "coder_ok"}, {Name: model.EventMarkAsk, Detail: model.MarkAskPrefix + "cfg.txt 第 1 行"}} {
			if _, err := e.bp.Apply(ctx, "R-p-3", ev); err != nil {
				t.Fatal(err)
			}
		}
		if m := e.machine("R-p-3"); m.State != blueprint.HoldPrivacy || !m.OpenAsk {
			t.Fatalf("held: %+v", m)
		}
		var id, what, opts string
		e.scan(`SELECT id, what, options FROM asks WHERE req_id = 'R-p-3' AND status = 'open'`, &id, &what, &opts)
		if what != "cfg.txt 第 1 行" || !strings.Contains(opts, "是假的，放行") || !strings.Contains(opts, "是真的，删掉") || strings.Contains(opts, `"drop"`) {
			t.Errorf("question %q options %s", what, opts)
		}
		if err := e.bp.OwnerAnswer(ctx, "R-p-3", id, answer); err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
		if m := e.machine("R-p-3"); m.State != state || m.OpenAsk {
			t.Errorf("after %s: %+v", answer, m)
		}
		if answer == OptionMarkReal {
			var problem string
			e.scan(`SELECT log_tail FROM findings WHERE kind = 'check' AND status = 'open'`, &problem)
			if !strings.Contains(problem, "is real") || !strings.Contains(problem, "cfg.txt 第 1 行") {
				t.Errorf("the coder's finding: %q", problem)
			}
		}
	}
}
