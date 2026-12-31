// Package ask turns OwnerAsk rows (E-ASK) into owner messages and owner taps
// into answers (D-012). It knows nothing about Telegram: a Sender carries the
// message, and a Deliver function (wired by the daemon) hands the answer to
// the state machine, so only Transition writes state (C-01).
package ask

import (
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/privguard"
)

// MaxCallbackData is Telegram's limit for a button's callback data, in bytes.
const MaxCallbackData = 64

const callbackPrefix = "ask|"

// Option is one button of an ask. Undo names the option that still takes this
// one back after it was chosen (D-720); empty for a final answer.
type Option struct{ ID, Label, Effect, Undo string }

// Ask is the owner-facing content of one E-ASK row.
type Ask struct {
	ID, ReqID, HItem, Subject string
	What, Changes, Checked    string
	Options                   []Option
	Recommended               string

	// The structured question (D-134); Category is empty for rows made before
	// it, which keep the what/changes/checked text.
	Category, Title, Situation string
	Facts                      []model.AskFact // shown by foreman status, never sent
	Inferred                   []string
}

// Validate enforces the one ask format of D-012: 2 or 3 options, exactly one
// of them recommended, and the what/changes/checked fields filled in.
func (a Ask) Validate() error {
	var errs []error
	if a.ID == "" || strings.ContainsAny(a.ID, "|\n") {
		errs = append(errs, errors.New("id is empty or contains | or a newline"))
	}
	for _, f := range []struct{ name, val string }{{"what", a.What}, {"changes", a.Changes}, {"checked", a.Checked}} {
		if strings.TrimSpace(f.val) == "" {
			errs = append(errs, fmt.Errorf("%s is empty", f.name))
		}
	}
	if n := len(a.Options); n < 2 || n > 3 {
		errs = append(errs, fmt.Errorf("%d options, want 2 or 3", n))
	}
	seen, rec := map[string]bool{}, 0
	for _, o := range a.Options {
		switch {
		case o.ID == "" || strings.Contains(o.ID, "|") || o.Label == "":
			errs = append(errs, fmt.Errorf("option %q needs an id without | and a label", o.ID))
		case seen[o.ID]:
			errs = append(errs, fmt.Errorf("option %q twice", o.ID))
		case len(CallbackData(a.ID, o.ID)) > MaxCallbackData:
			errs = append(errs, fmt.Errorf("option %q: callback data longer than %d bytes", o.ID, MaxCallbackData))
		}
		seen[o.ID] = true
		if o.ID == a.Recommended {
			rec++
		}
	}
	if rec != 1 {
		errs = append(errs, fmt.Errorf("recommended %q is not one of the options", a.Recommended))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("ask %s: %w", a.ID, err)
	}
	return nil
}

// Text is the message body: plain text, so nothing needs escaping.
func (a Ask) Text() string {
	return a.body()
}

func (a Ask) body() string {
	if a.Category != "" && a.Title != "" {
		var act string
		a.Situation, act = splitAction(a.Situation)
		return a.compactText(act)
	}
	var act string
	a.What, act = splitAction(a.What)
	return fmt.Sprintf("%s (%s) needs you\nWhat: %s\nChanges: %s\nChecked: %s\nRecommended: %s\n%s",
		a.ID, a.HItem, a.What, a.Changes, a.Checked, a.label(a.Recommended), act)
}

// ActionPrefix starts the one line every owner message ends with: what the owner
// has to do, or that nothing is needed (D-382).
const ActionPrefix = "你要做的："

// genericAction is the closing line of an ask whose producer wrote none.
const genericAction = ActionPrefix + "从下面的选项里点一个按钮做决定；每个选项后面写着各自的后果"

// splitAction takes the producer's action line out of s and returns the rest and
// that line, or the generic one when s has none.
func splitAction(s string) (rest, action string) {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, ActionPrefix) && action == "" {
			action = l
			continue
		}
		keep = append(keep, l)
	}
	if action == "" {
		action = genericAction
	}
	return strings.TrimRight(strings.Join(keep, "\n"), "\n"), action
}

func (a Ask) label(optionID string) string {
	for _, o := range a.Options {
		if o.ID == optionID {
			return o.Label
		}
	}
	return optionID
}

// ButtonLabel is the text of the button for o; the recommended one is marked.
func (a Ask) ButtonLabel(o Option) string {
	if o.ID == a.Recommended {
		return "★ " + o.Label
	}
	return o.Label
}

// CheckedTexts returns the message body and the label of each button (in option
// order) as privguard.Checked. An error means the ask must not be sent.
func (a Ask) CheckedTexts(c privguard.Checker) (text privguard.Checked, labels []privguard.Checked, err error) {
	text, _, err = privguard.CheckText(c, a.Text())
	if err != nil {
		return text, nil, err
	}
	for _, o := range a.Options {
		l, _, err := privguard.CheckText(c, a.ButtonLabel(o))
		if err != nil {
			return text, nil, err
		}
		labels = append(labels, l)
	}
	return text, labels, nil
}

// CallbackData encodes a tap on option optionID of ask askID.
func CallbackData(askID, optionID string) string { return callbackPrefix + askID + "|" + optionID }

// CallbackPrefix is what every ask button's callback data starts with.
func CallbackPrefix() string { return callbackPrefix }

// noteSuffix marks a button that sits on a main-window note instead of on the
// ask's own message (D-516). Option ids hold no "|", so it cannot be confused
// with part of an id.
const noteSuffix = "|n"

// NoteCallbackData is CallbackData for a button on a note about the ask: the
// same tap path, but the message keeps the note text when it is edited.
func NoteCallbackData(askID, optionID string) string {
	return CallbackData(askID, optionID) + noteSuffix
}

// ParseCallback decodes CallbackData and NoteCallbackData.
func ParseCallback(data string) (askID, optionID string, ok bool) {
	askID, optionID, _, ok = ParseCallbackNote(data)
	return askID, optionID, ok
}

// ParseCallbackNote is ParseCallback that also says whether the button was on a note.
func ParseCallbackNote(data string) (askID, optionID string, note, ok bool) {
	rest, ok := strings.CutPrefix(data, callbackPrefix)
	if !ok {
		return "", "", false, false
	}
	rest, note = strings.CutSuffix(rest, noteSuffix)
	askID, optionID, ok = strings.Cut(rest, "|")
	return askID, optionID, note, ok && askID != "" && optionID != ""
}
