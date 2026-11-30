package context

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// SummaryMax bounds the session-written text that is copied into an event
// detail (run note, failure finding, rescuer notebook).
const SummaryMax = 300

// AccessRequestEvent is the bad_result for a result with status access_request.
// Granting access is not wired yet (the sandbox does not apply grants), so the
// request is reported as an unusable result; the resource and the session's
// reason stay in the detail for the run note, the rescuer and the owner.
func AccessRequestEvent(res Result) model.Event {
	ev := res.Event
	ev.Note = res.Parsed.Note
	ev.Name = model.EventBadResult
	if a := res.Parsed.Access; a != nil && strings.TrimSpace(a.Resource) != "" {
		ev.Detail = "access_request: " + Bound(a.Resource) + ": " + Bound(a.Reason)
	} else {
		ev.Detail = "access_request without a resource" + DetailSuffix(res.Parsed.Note)
	}
	return ev
}

// ForemanDefectEvent is the foreman_defect event of a coder or reviewer result
// that carries foreman_defect (D-138 2). The text is the session's own, so it
// is redacted and bounded before it reaches the state machine; the reason is
// also the Run's note, which the rescuer notebook shows.
func ForemanDefectEvent(res Result) model.Event {
	ev := res.Event
	d := res.Parsed.ForemanDefect
	ev.Name = model.EventForemanDefect
	ev.Defect = &model.ForemanDefect{Reason: Bound(d.Reason), Evidence: Bound(d.Evidence), Workaround: Bound(d.Workaround)}
	ev.Note = "foreman_defect: " + ev.Defect.Reason
	ev.Detail = ev.Note
	return ev
}

// UnsupportedEvent is the bad_result for a status the stage does not handle;
// the status and the session's own text stay in the detail.
func UnsupportedEvent(res Result) model.Event {
	ev := res.Event
	ev.Note = res.Parsed.Note
	ev.Name, ev.Detail = model.EventBadResult, "unsupported result status "+Bound(res.Parsed.Status)+DetailSuffix(res.Parsed.Note)
	return ev
}

// Bound makes session-written text safe to store and show: redacted by
// privguard, control characters and newlines folded to spaces, cut to
// SummaryMax runes.
func Bound(s string) string {
	s = privguard.Redact(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if rs := []rune(s); len(rs) > SummaryMax {
		return string(rs[:SummaryMax]) + "..."
	}
	return s
}

// DetailSuffix is " (summary: ...)" for the session's own text, or "".
func DetailSuffix(text string) string {
	if t := Bound(text); t != "" {
		return " (summary: " + t + ")"
	}
	return ""
}

// rawDiagnosis reads what a result.json that failed validation still says,
// without trusting its shape: the status value and the session's own text
// (note, access.reason, summary, reason, message). It never fails.
func rawDiagnosis(raw []byte) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	str := func(v any) string { s, _ := v.(string); return s }
	var parts, texts []string
	if st := Bound(str(m["status"])); st != "" {
		parts = append(parts, "status "+st)
	}
	for _, k := range []string{"note", "summary", "reason", "message"} {
		if t := Bound(str(m[k])); t != "" {
			texts = append(texts, t)
		}
	}
	if acc, ok := m["access"].(map[string]any); ok {
		if t := Bound(str(acc["reason"])); t != "" {
			texts = append(texts, t)
		}
	}
	if len(texts) > 0 {
		parts = append(parts, "summary: "+strings.Join(texts, "; "))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}
