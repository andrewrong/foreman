package leaks

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/andrewrong/privguard"
)

// TextChecker checks what is sent to GitHub as a pull request's title and body
// and as a merge message: the word lists and privguard's rules replace lines,
// a marked line (D-709) and gitleaks send nothing. scanner is nil when the
// project waives gitleaks; ready refuses while the lists cannot be used, since
// privguard reads a missing list as no words (D-708). log gets the line and
// kind of what was replaced (D-740).
func TextChecker(gate privguard.PushGate, ready func() error, scanner *Scanner, log *slog.Logger) privguard.Checker {
	terms := privguard.TermsChecker{Path: gate.TermsPath, ProjectPath: gate.ProjectTermsPath, OwnSecrets: gate.OwnSecrets}
	listed := listedChecker{Checker: terms, gate: gate, ready: ready, log: log}
	if scanner == nil {
		return listed
	}
	return Checker{Inner: listed, Scanner: *scanner}
}

// listedChecker is Checker behind the lists it needs.
type listedChecker struct {
	privguard.Checker
	gate       privguard.PushGate
	ready      func() error
	log        *slog.Logger
	req, field string
}

// Field names whose text the next Check is given.
func (c listedChecker) Field(req, field string) privguard.Checker {
	c.req, c.field = req, field
	return c
}

func (c listedChecker) Check(text string) (out privguard.Checked, n int, err error) {
	if err := c.ready(); err != nil {
		return privguard.Checked{}, 0, err
	}
	err = Safely(func() (failed error) {
		if failed = MarkedText(c.gate, text); failed != nil {
			return fmt.Errorf("privacy gate: a marked line of the text matches, nothing sent: %w", failed)
		}
		out, n, failed = c.Checker.Check(text)
		if failed == nil && n > 0 && c.log != nil {
			found, ferr := TextFindings(c.gate, text)
			c.log.Warn("privacy gate replaced lines of a text bound for GitHub", "req", c.req, "field", c.field,
				"lines", strings.Join(Lines(found), " "), "count", n, "err", ferr)
		}
		return failed
	})
	return out, n, err
}

// BranchName refuses a name GitHub would show that the word lists or
// privguard's rules match (D-740); the error is a *privguard.Refusal then, its
// findings without what matched.
func BranchName(gate privguard.PushGate, name string) error {
	found, err := TextFindings(gate, name)
	if err == nil && len(found) > 0 {
		err = &privguard.Refusal{Findings: found}
	}
	return err
}
