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
	Path, Text string // Text is all lines of the finding
	Last       int    // the last of them
	Spans      bool   // the rule can go on over several lines, so Text need not be all (D-721)
}

// Line is the content of a finding in a file; false for any other finding (a
// commit message, a whole file). File is "path@commit", with "+last" for a
// finding of several lines or of a project's rule that can match over them.
func Line(ctx context.Context, dir string, f privguard.Finding) (c Content, ok bool) {
	at := strings.LastIndex(f.File, "@")
	if at < 0 || f.Line < 1 || strings.HasPrefix(f.File, message) {
		return Content{}, false
	}
	c.Path, c.Last = f.File[:at], lastLine(f)
	c.Spans = severalLines(f.Kind) || c.Last > 0
	commit, _, _ := strings.Cut(f.File[at+1:], "+")
	body, err := gitBytes(ctx, dir, nil, "cat-file", "blob", commit+":"+c.Path)
	c.Text = block(string(body), f.Line, c.Last)
	return c, err == nil && c.Text != ""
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
		for _, l := range t.Lines {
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
	heads, err := markedAtHead(ctx, strict, dir, head, trusted)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range heads {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out, func(name string) string { return maskName(strict, name) }, nil
}

// markedAtHead returns what strict finds on the marked lines of the changed
// files as they are at head, of the kinds that can go on over several lines.
func markedAtHead(ctx context.Context, strict *privguard.Scanner, dir, head, trusted string) ([]privguard.Finding, error) {
	run := func(args ...string) (string, error) {
		body, err := gitBytes(ctx, dir, nil, args...)
		return string(body), err
	}
	paths, err := changedWithMark(run, trusted, head, gitleaksMark, privguardMark)
	if err != nil {
		return nil, err
	}
	var out []privguard.Finding
	for _, path := range paths {
		body, err := run("cat-file", "blob", head+":"+path)
		if err != nil {
			return nil, err
		}
		for i, text := range strings.Split(body, "\n") {
			if !hasMark(text) {
				continue
			}
			for _, f := range strict.ScanText(filepath.ToSlash(path), text) {
				f.File, f.Line = path+"@"+head[:8], i+1
				if severalLines(f.Kind) && !trustedMark(ctx, dir, trusted, f) {
					out = append(out, f)
				}
			}
		}
	}
	return out, nil
}

// trustedMark reports whether the default branch's file, at rev, has the content
// of a marked finding as it stands: that mark keeps working (D-709).
func trustedMark(ctx context.Context, dir, rev string, f privguard.Finding) bool {
	c, ok := Line(ctx, dir, f)
	if !ok {
		return false
	}
	before, err := gitBytes(ctx, dir, nil, "cat-file", "blob", rev+":"+c.Path)
	if err != nil || !c.Spans {
		return err == nil && holds(string(before), c.Text)
	}
	now, err := gitBytes(ctx, dir, nil, "cat-file", "blob", f.File[len(c.Path)+1:]+":"+c.Path)
	return err == nil && sameBlock(f.Kind, string(now), string(before), f.Line, c.Last)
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
