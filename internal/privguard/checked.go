package privguard

import "errors"

// Checked is text that has passed the P2 rules and the owner's terms list: a
// line that matched is already replaced by Placeholder. It can only be made by
// a Checker (LineRedactor.Check or TermsChecker.Check), so a function that
// takes Checked cannot be handed a raw string (D-126 5). The zero value is the
// empty text.
type Checked struct{ text string }

// String is the checked text.
func (c Checked) String() string { return c.text }

// Checker turns text into Checked and says how many lines it replaced. An
// error means the text must not leave the machine (for example the terms list
// cannot be read).
type Checker interface {
	Check(text string) (Checked, int, error)
}

// ErrNoChecker is returned when a sender was built without a Checker: nothing
// is sent.
var ErrNoChecker = errors.New("privguard: no checker configured, nothing is sent")

// CheckText is c.Check, failing closed on a nil Checker.
func CheckText(c Checker, text string) (Checked, int, error) {
	if c == nil {
		return Checked{}, 0, ErrNoChecker
	}
	return c.Check(text)
}

// Check redacts text by whole lines, like Redact, and returns it as Checked. A
// nil receiver is an error (unlike Redact, which then changes nothing).
func (r *LineRedactor) Check(text string) (Checked, int, error) {
	if r == nil {
		return Checked{}, 0, ErrNoChecker
	}
	out, n := r.Redact(text)
	return Checked{text: out}, n, nil
}

// TermsChecker is a Checker that reads the owner's terms list at Path on
// every call, so an edit takes effect at once and an unreadable list stops the
// text (D-124 4).
type TermsChecker struct {
	Path string
	// ProjectPath is the project's own list, added to Path's terms; empty: none.
	ProjectPath string
	// OwnSecrets are values foreman holds; a line holding one is replaced.
	OwnSecrets []string
}

// Check implements Checker.
func (t TermsChecker) Check(text string) (Checked, int, error) {
	terms, err := LoadTermsAll(t.Path, t.ProjectPath)
	if err != nil {
		return Checked{}, 0, err
	}
	r, err := NewLineRedactor(terms, t.OwnSecrets...)
	if err != nil {
		return Checked{}, 0, err
	}
	return r.Check(text)
}

// SecretsChecker is the Checker for text only the owner reads (Telegram,
// foreman status; D-132): a line holding a secret (token, private key, URL
// credentials) is replaced; paths, account names and the terms list are not
// checked, because the owner needs to see them.
type SecretsChecker struct{ OwnSecrets []string }

// Check implements Checker.
func (c SecretsChecker) Check(text string) (Checked, int, error) {
	sc, err := New(Config{SecretsOnly: true, OwnSecrets: c.OwnSecrets})
	if err != nil {
		return Checked{}, 0, err
	}
	return (&LineRedactor{sc: sc}).Check(text)
}
