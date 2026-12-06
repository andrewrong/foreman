package intake

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

const id = "R-p-3"

// ready is a draft that passes every check: size s with its single step.
func ready() model.Draft {
	return model.Draft{SchemaVersion: 1, ReqID: id, Size: model.SizeS, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100,
		Spec: model.Spec{Title: "poll interval", Goal: "the owner wants to slow polling when quota is tight",
			Current: []model.Ref{{Module: "forge", Path: "internal/forge/ops"}},
			Change:  []string{"read the interval from runtime.toml"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "当 runtime.toml 的 forge.poll_interval 改变时，系统应当在下一轮轮询使用新值",
				Verify: model.VerifyTest, VerifyDetail: "the next poll waits the new interval", SandboxOK: true}}},
		SingleStep: &model.SingleStep{Goal: "forge reads the interval", Acceptance: []string{"A1"}, Touches: []string{"forge"}}}
}

func marshal(t *testing.T, d model.Draft) []byte {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func finish(t *testing.T, raw []byte, reply string) *model.IntakeOut {
	t.Helper()
	var rp []byte
	if reply != "" {
		rp = []byte(reply)
	}
	ev := Finish(raw, rp, model.Event{Usage: model.Usage{Known: true, Turns: 2}}, id, validate.LocalEnv{})
	if ev.Name != model.EventIntakeOK || ev.Intake == nil || !ev.Usage.Known {
		t.Fatalf("event %+v, want intake_ok carrying the usage", ev)
	}
	return ev.Intake
}

// PI-3, D-065: Sonnet by default, Opus when the draft is size l; an owner who
// configures Opus for the role gets it for every size.
func TestIntakeModelSelection(t *testing.T) {
	cases := []struct {
		configured string
		size       model.Size
		want       string
	}{
		{"sonnet", model.SizeS, "sonnet"}, {"sonnet", model.SizeM, "sonnet"}, {"sonnet", model.SizeL, "opus"},
		{"opus", model.SizeS, "opus"}, {"opus", model.SizeL, "opus"},
	}
	for _, c := range cases {
		if got := ModelFor(c.configured, c.size); got != c.want {
			t.Errorf("ModelFor(%q, %s) = %q, want %q", c.configured, c.size, got, c.want)
		}
	}
}

func TestIntakeFinishReadyDraftIsSubmittable(t *testing.T) {
	out := finish(t, marshal(t, ready()), "Looks complete. Submit when you like.")
	if !out.Submittable || len(out.Problems) != 0 || out.Draft == nil || out.Reply != "Looks complete. Submit when you like." {
		t.Errorf("%+v", out)
	}
}

// PI-4: an incomplete draft is kept; a draft that claims ready but fails the
// rules is kept too, with the reasons for the next turn and no submit.
func TestIntakeFinishKeepsDraftsThatAreNotReady(t *testing.T) {
	partial := model.Draft{SchemaVersion: 1, ReqID: id, Size: model.SizeM, OpenQuestions: []string{"which module?"}}
	out := finish(t, marshal(t, partial), "Which module?")
	if out.Draft == nil || out.Submittable || len(out.Problems) != 0 || len(out.Raw) == 0 {
		t.Errorf("partial draft: %+v", out)
	}

	bad := ready()
	bad.SingleStep, bad.Spec.Outcome = nil, nil
	out = finish(t, marshal(t, bad), "Done.")
	joined := strings.Join(out.Problems, "\n")
	if out.Draft == nil || out.Submittable || !strings.Contains(joined, "single_step") || !strings.Contains(joined, "outcome") {
		t.Errorf("ready but invalid: submittable %v, problems %q", out.Submittable, joined)
	}

	open := ready()
	open.OpenQuestions = []string{"still unsure"}
	if out := finish(t, marshal(t, open), "?"); out.Submittable || !strings.Contains(strings.Join(out.Problems, "\n"), "open_questions") {
		t.Errorf("open questions must block a submit: %+v", out)
	}
}

func TestIntakeFinishRefusesUnusableDrafts(t *testing.T) {
	wrongID := ready()
	wrongID.ReqID = "R-p-9"
	wrongSize := ready()
	wrongSize.Size = "xl"
	wrongVersion := ready()
	wrongVersion.SchemaVersion = 2
	for name, raw := range map[string][]byte{
		"not json": []byte("{"), "unknown field": []byte(`{"schema_version":1,"bogus":true}`),
		"wrong req_id": marshal(t, wrongID), "wrong size": marshal(t, wrongSize), "wrong version": marshal(t, wrongVersion),
	} {
		out := finish(t, raw, "reply")
		if out.Draft != nil || out.Submittable || len(out.Problems) == 0 || len(out.Raw) != 0 {
			t.Errorf("%s: a refused draft must not be kept: %+v", name, out)
		}
	}
	if out := finish(t, nil, "only a reply"); out.Draft != nil || len(out.Problems) == 0 {
		t.Errorf("reply without draft.json: %+v", out)
	}
}

func TestIntakeFinishReply(t *testing.T) {
	raw := marshal(t, ready())
	if out := finish(t, raw, "  \n"); !strings.Contains(out.Reply, "no reply") {
		t.Errorf("a blank reply gets a stand-in: %q", out.Reply)
	}
	long := strings.Repeat("好", MaxReply+100)
	if out := finish(t, raw, long); len([]rune(out.Reply)) != MaxReply || !strings.HasSuffix(out.Reply, "…") {
		t.Errorf("a long reply is cut to %d characters, got %d", MaxReply, len([]rune(out.Reply)))
	}
	ev := Finish(nil, nil, model.Event{Name: model.EventInfra, Detail: "session timed out"}, id, validate.LocalEnv{})
	if ev.Name != model.EventInfra || ev.Intake != nil {
		t.Errorf("no files at all keeps the session's own event: %+v", ev)
	}
}

// The Telegram intake and the inbox share validate.Draft: an oversized draft
// is not submittable and carries the same numbered reasons the inbox writes.
func TestDraftValidatedByBothEntries(t *testing.T) {
	d := ready()
	d.EstLines = 950
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	want, _, _ := validate.Draft(d)
	ev := Finish(raw, []byte("ok"), model.Event{}, d.ReqID, validate.LocalEnv{})
	if ev.Intake == nil || ev.Intake.Submittable || !slices.Equal(ev.Intake.Problems, want) || len(want) != 1 || !strings.Contains(want[0], "估计行数 950 > 800") {
		t.Fatalf("intake verdict %+v, want not submittable with %v", ev.Intake, want)
	}
}

// test:intake-rejects-local-env-acceptance (D-296): the intake session's verdict
// carries the local-environment problem of a command item that needs a build tag
// the project's L0 does not run, so the drafter sees it on its next turn; the same
// draft is submittable when the project's L0 provides the tag.
func TestIntakeRejectsLocalEnvAcceptance(t *testing.T) {
	d := ready()
	d.Spec.Outcome[0].Verify, d.Spec.Outcome[0].VerifyDetail = model.VerifyCommand, "go test -tags pg ./store/..."
	raw := marshal(t, d)
	ev := Finish(raw, []byte("ok"), model.Event{}, d.ReqID, validate.LocalEnv{L0: "go test ./..."})
	if ev.Intake == nil || ev.Intake.Submittable || len(ev.Intake.Problems) != 1 || !strings.Contains(ev.Intake.Problems[0], "A1") || !strings.Contains(ev.Intake.Problems[0], "build tag pg") {
		t.Fatalf("verdict %+v, want not submittable naming A1 and the build tag", ev.Intake)
	}
	ev = Finish(raw, []byte("ok"), model.Event{}, d.ReqID, validate.LocalEnv{L0: "go test -tags pg ./..."})
	if ev.Intake == nil || !ev.Intake.Submittable {
		t.Fatalf("verdict %+v, want submittable when L0 provides the tag", ev.Intake)
	}
}
