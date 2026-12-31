package leaks

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/andrewrong/privguard"
)

// The inline marks a coder can add. A new one hides nothing from the gate
// until the owner approves the line (D-709); one the default branch already has
// on the same unchanged line keeps working.
const (
	gitleaksMark  = "gitleaks:allow"
	privguardMark = "privguard:allow"
)

// message is how a finding in a commit message is named.
const message = "commit message@"

// Content is what a finding in a file is about.
type Content struct {
	Path  string
	Found string // the lines the scanner names
	Whole string // the lines an approval covers (extent)
	Last  int    // the last line of Whole
	Open  bool   // Whole is a private key whose end cannot be told
}

// Line is the content of a finding in a file; false for any other finding (a
// commit message, a whole file). File is "path@commit", with "+last" for a
// finding of several lines.
func Line(ctx context.Context, dir string, f privguard.Finding) (c Content, ok bool) {
	at := strings.LastIndex(f.File, "@")
	if at < 0 || f.Line < 1 || strings.HasPrefix(f.File, message) {
		return Content{}, false
	}
	c.Path = f.File[:at]
	commit, _, _ := strings.Cut(f.File[at+1:], "+")
	raw, err := gitBytes(ctx, dir, nil, "cat-file", "blob", commit+":"+c.Path)
	if err != nil {
		return c, false
	}
	body := string(raw)
	c.Found = block(body, f.Line, lastLine(f))
	last, known := extent(strings.Split(body, "\n"), f.Kind, f.Line, lastLine(f))
	c.Whole, c.Last, c.Open = block(body, f.Line, last), last, !known
	return c, c.Found != ""
}

// lastLine is where a finding of several lines ends, 0 for one of one line.
func lastLine(f privguard.Finding) int {
	_, last, _ := strings.Cut(f.File[strings.LastIndex(f.File, "@")+1:], "+")
	end, _ := strconv.Atoi(last)
	return end
}

// Marked returns what gate's rules find on the marked lines base..head adds,
// honouring no mark, and how to show a file name without what it refuses.
// trusted is the default branch, as in Scan; "" means base.
func Marked(ctx context.Context, gate privguard.PushGate, dir, base, head, trusted string) ([]privguard.Finding, func(string) string, error) {
	strict, err := strictScanner(gate)
	if err != nil {
		return nil, nil, err
	}
	if trusted == "" {
		trusted = base
	} else {
		at, err := gitBytes(ctx, dir, nil, "merge-base", head, trusted)
		if err != nil {
			return nil, nil, err
		}
		trusted = strings.TrimSpace(string(at))
	}
	added, err := privguard.AddedTexts(ctx, dir, base, head)
	if err != nil {
		return nil, nil, err
	}
	var out []privguard.Finding
	for _, t := range added {
		name := message + t.Commit[:8]
		if t.Path != "" {
			name = t.Path + "@" + t.Commit[:8]
		}
		lines := t.Lines
		if t.Path != "" && slices.ContainsFunc(lines, func(l privguard.CommittedLine) bool { return l.InKey }) {
			body, err := gitBytes(ctx, dir, nil, "cat-file", "blob", t.Commit+":"+t.Path)
			if err != nil {
				return nil, nil, err
			}
			lines = append(slices.Clone(lines), changedKeys(strings.Split(string(body), "\n"), lines)...)
		}
		for _, l := range lines {
			if !hasMark(l.Text) {
				continue
			}
			for _, f := range strict.ScanText(filepath.ToSlash(t.Path), l.Text) {
				f.File, f.Line = name, l.Number
				if !slices.Contains(out, f) && !trustedMark(ctx, dir, trusted, f) {
					out = append(out, f)
				}
			}
		}
	}
	return out, func(name string) string { return maskName(strict, name) }, nil
}

// trustedMark reports whether the default branch's file, at rev, has the whole
// content of a marked finding as it stands: that mark keeps working (D-709).
func trustedMark(ctx context.Context, dir, rev string, f privguard.Finding) bool {
	c, ok := Line(ctx, dir, f)
	if !ok {
		return false
	}
	before, err := gitBytes(ctx, dir, nil, "cat-file", "blob", rev+":"+c.Path)
	return err == nil && holds(string(before), c.Whole)
}

func hasMark(line string) bool {
	return strings.Contains(line, gitleaksMark) || strings.Contains(line, privguardMark)
}

// strictScanner is gate's text rules honouring no mark.
func strictScanner(gate privguard.PushGate) (*privguard.Scanner, error) {
	var terms []string
	if !gate.BuiltinOnly {
		var err error
		if terms, err = privguard.LoadTermsAll(gate.TermsPath, gate.ProjectTermsPath); err != nil {
			return nil, err
		}
	}
	return privguard.New(privguard.Config{Literals: terms, NoMarkers: true, OwnSecrets: gate.OwnSecrets})
}

// MarkedText refuses text bound for GitHub (a pull request's, a merge message)
// that gate's rules match on a marked line: a mark in a text never counts.
func MarkedText(gate privguard.PushGate, text string) error {
	strict, err := strictScanner(gate)
	if err != nil {
		return err
	}
	var found []privguard.Finding
	for i, line := range strings.Split(text, "\n") {
		if !hasMark(line) {
			continue
		}
		for _, f := range strict.ScanText("text", line) {
			f.Line = i + 1
			found = append(found, f)
		}
	}
	if len(found) > 0 {
		return &privguard.Refusal{Findings: found}
	}
	return nil
}

// Name is a finding's rule as an approval records it, e.g.
// "gitleaks/generic-api-key".
func Name(f privguard.Finding) string { return f.Rule + "/" + f.Kind }
