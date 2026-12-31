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

// Line is the line a finding in a file is about; false for any other finding
// (a commit message, a whole file). File is "path@commit".
func Line(ctx context.Context, dir string, f privguard.Finding) (path, line string, ok bool) {
	at := strings.LastIndex(f.File, "@")
	if at < 0 || f.Line < 1 || strings.HasPrefix(f.File, message) {
		return "", "", false
	}
	path = f.File[:at]
	body, err := gitBytes(ctx, dir, nil, "cat-file", "blob", f.File[at+1:]+":"+path)
	lines := strings.Split(string(body), "\n")
	if err != nil || f.Line > len(lines) {
		return "", "", false
	}
	return path, lines[f.Line-1], true
}

// GitleaksMarked returns the line of a gitleaks finding that only a mark on it
// keeps from the projects' CI, which honours the mark.
func GitleaksMarked(ctx context.Context, dir string, f privguard.Finding) (path, line string, ok bool) {
	path, line, ok = Line(ctx, dir, f)
	return path, line, ok && strings.Contains(line, gitleaksMark)
}

// Marked returns what gate's rules find on the marked lines base..head adds,
// honouring no mark. trusted is the default branch, as in Scan; "" means base.
func Marked(ctx context.Context, gate privguard.PushGate, dir, base, head, trusted string) ([]privguard.Finding, error) {
	var terms []string
	if !gate.BuiltinOnly {
		var err error
		if terms, err = privguard.LoadTermsAll(gate.TermsPath, gate.ProjectTermsPath); err != nil {
			return nil, err
		}
	}
	strict, err := privguard.New(privguard.Config{Literals: terms, NoMarkers: true, OwnSecrets: gate.OwnSecrets})
	if err != nil {
		return nil, err
	}
	if trusted == "" {
		trusted = base
	} else {
		at, err := gitBytes(ctx, dir, nil, "merge-base", head, trusted)
		if err != nil {
			return nil, err
		}
		trusted = strings.TrimSpace(string(at))
	}
	added, err := privguard.AddedTexts(ctx, dir, base, head)
	if err != nil {
		return nil, err
	}
	var out []privguard.Finding
	for _, t := range added {
		name := message + t.Commit[:8]
		if t.Path != "" {
			name = t.Path + "@" + t.Commit[:8]
		}
		for _, l := range t.Lines {
			if !strings.Contains(l.Text, gitleaksMark) && !strings.Contains(l.Text, privguardMark) {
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
	return out, nil
}

// Name is a finding's rule as an approval records it, e.g.
// "gitleaks/generic-api-key".
func Name(f privguard.Finding) string { return f.Rule + "/" + f.Kind }

// At is "file line n" of a finding, for the owner.
func At(f privguard.Finding) string {
	path := f.File
	if at := strings.LastIndex(path, "@"); at >= 0 {
		path = path[:at]
	}
	return privguard.Redact(path) + " 第 " + strconv.Itoa(f.Line) + " 行"
}
