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

// hasLine reports whether the file at rev has exactly this line.
func hasLine(ctx context.Context, dir, rev, path, line string) bool {
	body, err := gitBytes(ctx, dir, nil, "cat-file", "blob", rev+":"+path)
	return err == nil && slices.Contains(strings.Split(string(body), "\n"), line)
}

// Line is the lines a finding in a file is about; false for any other finding
// (a commit message, a whole file). File is "path@commit", with "+last" for a
// finding of several lines.
func Line(ctx context.Context, dir string, f privguard.Finding) (path, lines string, ok bool) {
	at := strings.LastIndex(f.File, "@")
	if at < 0 || f.Line < 1 || strings.HasPrefix(f.File, message) {
		return "", "", false
	}
	path = f.File[:at]
	commit, _, _ := strings.Cut(f.File[at+1:], "+")
	body, err := gitBytes(ctx, dir, nil, "cat-file", "blob", commit+":"+path)
	lines = block(string(body), f.Line, lastLine(f))
	return path, lines, err == nil && lines != ""
}

// lastLine is where a finding of several lines ends, 0 for one of one line.
func lastLine(f privguard.Finding) int {
	_, last, _ := strings.Cut(f.File[strings.LastIndex(f.File, "@")+1:], "+")
	end, _ := strconv.Atoi(last)
	return end
}

// GitleaksMarked returns the lines of a gitleaks finding that only a mark on
// them keeps from the projects' CI, which honours the mark.
func GitleaksMarked(ctx context.Context, dir string, f privguard.Finding) (path, lines string, ok bool) {
	path, lines, ok = Line(ctx, dir, f)
	return path, lines, ok && strings.Contains(lines, gitleaksMark)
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
			if t.Path != "" && hasLine(ctx, dir, trusted, t.Path, l.Text) {
				continue
			}
			for _, f := range strict.ScanText(filepath.ToSlash(t.Path), l.Text) {
				f.File, f.Line = name, l.Number
				if !slices.Contains(out, f) {
					out = append(out, f)
				}
			}
		}
	}
	return out, func(name string) string { return maskName(strict, name) }, nil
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
