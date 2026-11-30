package ask

import "errors"

// Checked is owner-facing text that went through the owner's privacy check
// (privguard P2 plus the sensitive-terms list, D-126 3). Every Sender takes
// Checked, and only Check makes it, so a raw string cannot be sent.
//
// This package may not import internal/privguard (modules.yaml: notify uses),
// so the check is an interface the composition root fills from privguard.
type Checked struct{ text string }

// String is the checked text.
func (c Checked) String() string { return c.text }

// Checker redacts text and reports how many lines it replaced. An error means
// the text must not be sent (for example the terms list cannot be read).
type Checker interface {
	Check(text string) (redacted string, replaced int, err error)
}

// ErrNoChecker is returned when a sender was built without a Checker: nothing
// is sent.
var ErrNoChecker = errors.New("notify: no privacy checker configured, nothing is sent")

// Check makes Checked from text with c. A nil Checker fails closed.
func Check(c Checker, text string) (Checked, error) {
	if c == nil {
		return Checked{}, ErrNoChecker
	}
	out, _, err := c.Check(text)
	if err != nil {
		return Checked{}, err
	}
	return Checked{text: out}, nil
}
