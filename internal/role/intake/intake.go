// Package intake judges the output of an intake Run (spec/design/
// protocol-intake.yaml, D-098): draft.json, the draft after this turn, and
// reply.md, what the owner reads. Finish turns what a finished session left
// into the event value for the scheduler (MD-7: this package never calls
// state.Transition) and chooses the model of a turn (PI-3).
package intake

import (
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// Files an intake session writes in its run directory.
const (
	DraftFile = "draft.json"
	ReplyFile = "reply.md"
)

// MaxReply is the longest reply sent to the owner, in characters (D-098 ③).
// A longer one is cut: Telegram refuses messages over 4096.
const MaxReply = 3500

// UpgradeModel is the model of an intake turn once the draft is size l (PI-3).
const UpgradeModel = "opus"

// ModelFor is the model of an intake Run: the configured one (role.intake.model,
// Sonnet by default, so an owner who wants Opus sets it) unless the draft is
// size l, which takes Opus (PI-3, D-065).
func ModelFor(configured string, size model.Size) string {
	if size == model.SizeL {
		return UpgradeModel
	}
	return configured
}

// Finish maps what a finished intake session left to an event. rawDraft and
// rawReply are the contents of draft.json and reply.md (nil when missing) and
// ev the event the session machinery made of the session's end (usage, and
// infra or bad_result when no draft.json exists). With neither file the event
// is returned as it is; otherwise it is intake_ok with the reply and the
// verdict on the draft: a draft that cannot be read, or has the wrong req_id
// or size, is refused (IntakeOut.Draft nil); one that is readable but not yet
// valid is kept (a draft may be incomplete, PI-4) with the reasons for the next
// turn, and only a ready draft that passes every check is Submittable.
func Finish(rawDraft, rawReply []byte, ev model.Event, reqID string, env validate.LocalEnv) model.Event {
	if rawDraft == nil && rawReply == nil {
		return ev
	}
	out := &model.IntakeOut{Reply: reply(rawReply)}
	switch {
	case rawDraft == nil:
		out.Problems = []string{DraftFile + " is missing: write it every turn"}
	default:
		judge(out, rawDraft, reqID, env)
	}
	ev.Name, ev.Intake = model.EventIntakeOK, out
	return ev
}

func reply(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "(this turn left no reply; say what you want changed and I will try again)"
	}
	if r := []rune(text); len(r) > MaxReply {
		text = string(r[:MaxReply-1]) + "…"
	}
	return text
}

// judge reads draft.json into out.
func judge(out *model.IntakeOut, raw []byte, reqID string, env validate.LocalEnv) {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		out.Problems = []string{err.Error()}
		return
	}
	var refused []string
	if d.SchemaVersion != validate.DraftSchemaVersion {
		refused = append(refused, fmt.Sprintf("schema_version: %d is not supported (want %d)", d.SchemaVersion, validate.DraftSchemaVersion))
	}
	if d.ReqID != reqID {
		refused = append(refused, fmt.Sprintf("req_id: %q must be %q", d.ReqID, reqID))
	}
	if d.Size != model.SizeS && d.Size != model.SizeM && d.Size != model.SizeL {
		refused = append(refused, fmt.Sprintf("size: %q is not s, m or l", d.Size))
	}
	if len(refused) > 0 {
		out.Problems = refused
		return
	}
	out.Draft, out.Raw = &d, raw
	if !d.Ready {
		return
	}
	problems, _, _ := validate.DraftFor(d, env)
	out.Problems, out.Submittable = problems, len(problems) == 0
}
