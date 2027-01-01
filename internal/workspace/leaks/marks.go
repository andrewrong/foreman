package leaks

import (
	"context"
	"errors"
	"maps"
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
	if f.Kind == reasonKind {
		c.Text = strings.Join(reasonsAt(string(body))[f.Line], "\n")
	}
	return c, err == nil && c.Text != ""
}

// lastLine is where a finding of several lines ends, 0 for one of one line.
func lastLine(f privguard.Finding) int {
	_, last, _ := strings.Cut(f.File[strings.LastIndex(f.File, "@")+1:], "+")
	end, _ := strconv.Atoi(last)
	return end
}

// Marked sorts out the marks of base..head. pushed is what gate found there.
// found is that without what a mark of the default branch hides; strict is what
// gate's rules find on the other marked lines, honouring no mark, and the
// reasons the change registers; shown writes a file name without what the rules
// refuse. trusted is the default branch, as in Scan; "" means base.
func Marked(ctx context.Context, gate privguard.PushGate, dir, base, head, trusted string, pushed []privguard.Finding) (found, strict []privguard.Finding, shown func(string) string, err error) {
	j, err := newJudge(ctx, gate, dir, base, head, trusted)
	if err != nil {
		return nil, nil, nil, err
	}
	found, strict = j.sort(pushed)
	added, err := privguard.AddedTexts(ctx, dir, base, head)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, t := range added {
		name := message + t.Commit[:8]
		if t.Path != "" {
			name = t.Path + "@" + t.Commit[:8]
		}
		for _, l := range t.Lines {
			if !hasMark(l.Text) {
				continue
			}
			// In its file too: some rules want its name or the line before.
			for _, f := range append(j.strict.ScanText(filepath.ToSlash(t.Path), l.Text), j.inFile(j.strict, name, l.Number)...) {
				f.File, f.Line = name, l.Number
				if !slices.Contains(strict, f) && !j.counts(f) {
					strict = append(strict, f)
				}
			}
		}
	}
	reasons, err := newReasons(j.git, head, j.trusted)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, f := range append(j.heads, reasons...) {
		if !slices.Contains(strict, f) {
			strict = append(strict, f)
		}
	}
	return found, strict, func(name string) string { return maskName(j.strict, name) }, nil
}

// SessionCheck is gate.Check for a coder's own run, which cannot know what the
// owner approved: every gitleaks:allow counts, and the check stage asks about it.
func SessionCheck(ctx context.Context, gate privguard.PushGate, dir, base, head string) error {
	err := gate.Check(ctx, dir, base, head)
	var refused *privguard.Refusal
	if !errors.As(err, &refused) {
		return err
	}
	j, err := newScanners(ctx, gate, dir)
	if err != nil {
		return err
	}
	if found, _ := j.sort(refused.Findings); len(found) > 0 {
		return &privguard.Refusal{Findings: found}
	}
	return nil
}

// judge says which marks of a change count.
type judge struct {
	git func(args ...string) (string, error)
	// strict honours no mark, lenient every gitleaks:allow.
	strict, lenient *privguard.Scanner
	trusted         string              // the default branch as of the change; "": every mark counts
	heads           []privguard.Finding // see keysAtHead
	oldKeys         map[string]bool
}

func newScanners(ctx context.Context, gate privguard.PushGate, dir string) (j judge, err error) {
	j.git = func(args ...string) (string, error) {
		body, err := gitBytes(ctx, dir, nil, args...)
		return string(body), err
	}
	if j.strict, err = textScanner(gate, true); err == nil {
		j.lenient, err = textScanner(gate, false)
	}
	return j, err
}

func newJudge(ctx context.Context, gate privguard.PushGate, dir, base, head, trusted string) (judge, error) {
	j, err := newScanners(ctx, gate, dir)
	if err != nil {
		return j, err
	}
	j.trusted = base
	if trusted != "" {
		at, err := j.git("merge-base", head, trusted)
		if err != nil {
			return j, err
		}
		j.trusted = strings.TrimSpace(at)
	}
	j.heads, j.oldKeys, err = keysAtHead(j.git, j.strict, head, j.trusted)
	return j, err
}

// sort parts what the push gate found: marked is on a line with a mark that
// does not count, found is the rest without what a mark that counts hides.
// privguard alone would have that mark registered (D-723), so neither keeps its
// note on how to.
func (j judge) sort(pushed []privguard.Finding) (found, marked []privguard.Finding) {
	for _, f := range pushed {
		f = privguard.Finding{Rule: f.Rule, Kind: f.Kind, File: f.File, Line: f.Line, Image: f.Image}
		line := j.line(f)
		switch {
		case !hasMark(line):
			found = append(found, f)
		case !j.counts(f):
			marked = append(marked, f)
		case !strings.Contains(line, gitleaksMark) || slices.ContainsFunc(j.inFile(j.lenient, f.File, f.Line), func(o privguard.Finding) bool {
			return o.Rule == f.Rule && o.Kind == f.Kind
		}):
			found = append(found, f)
		}
	}
	return found, marked
}

func (j judge) counts(f privguard.Finding) bool {
	return j.trusted == "" || trustedMark(j.git, j.trusted, f, j.oldKeys)
}

// line is the line of a finding, "" for one that is about no line of a file.
func (j judge) line(f privguard.Finding) string {
	body, ok := j.body(f.File)
	if !ok {
		return ""
	}
	return block(body, f.Line, f.Line)
}

// inFile is what sc finds on the line of file ("path@commit"), reading it whole.
func (j judge) inFile(sc *privguard.Scanner, file string, line int) []privguard.Finding {
	body, ok := j.body(file)
	if !ok {
		return nil
	}
	path := file[:strings.LastIndex(file, "@")]
	return slices.DeleteFunc(sc.Scan(filepath.ToSlash(path), []byte(body)), func(f privguard.Finding) bool { return f.Line != line })
}

// body is the file a finding names as "path@commit".
func (j judge) body(file string) (string, bool) {
	at := strings.LastIndex(file, "@")
	if at < 0 || strings.HasPrefix(file, message) {
		return "", false
	}
	body, err := j.git("cat-file", "blob", file[at+1:]+":"+file[:at])
	return body, err == nil
}

// keysAtHead returns the private keys of the changed files, as they are at
// head, that are not the default branch's but were or are marked: what a commit
// deletes or moves into an old block is on no added line. old are the default
// branch's, in the files changed since.
func keysAtHead(run func(...string) (string, error), strict *privguard.Scanner, head, trusted string) (out []privguard.Finding, old map[string]bool, err error) {
	was, now, err := changedFiles(run, trusted, head)
	if err != nil {
		return nil, nil, err
	}
	old = map[string]bool{}
	marked := map[string]bool{} // first lines of the old keys with a mark
	err = eachKey(run, trusted, was, func(_ string, _ int, first, key string) {
		old[key] = true
		marked[first] = marked[first] || hasMark(key)
	})
	if err != nil {
		return nil, nil, err
	}
	err = eachKey(run, head, now, func(path string, line int, first, key string) {
		if old[key] || !hasMark(first) && !marked[first] {
			return
		}
		for _, f := range strict.ScanText(filepath.ToSlash(path), first) {
			if f.File, f.Line = path+"@"+head[:8], line; f.Kind == privateKey {
				out = append(out, f)
			}
		}
	})
	return out, old, err
}

// eachKey calls f with every private key in files, as rev has them.
func eachKey(run func(...string) (string, error), rev string, files map[string]string, f func(path string, line int, first, key string)) error {
	files, err := holding(run, rev, files, begin)
	if err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		body, err := run("cat-file", "blob", files[path])
		if err != nil {
			return err
		}
		keys := keyBlocks(body)
		for _, line := range slices.Sorted(maps.Keys(keys)) {
			key := keys[line]
			first, _, _ := strings.Cut(key, "\n")
			f(path, line, first, key)
		}
	}
	return nil
}

// trustedMark reports whether the default branch has the content of a marked
// finding as it stands: that mark keeps working (D-709). A private key is one
// of oldKeys, anything else is in the same file at rev.
func trustedMark(run func(...string) (string, error), rev string, f privguard.Finding, oldKeys map[string]bool) bool {
	i := strings.LastIndex(f.File, "@")
	if i < 0 || strings.HasPrefix(f.File, message) {
		return false
	}
	path, commit := f.File[:i], f.File[i+1:]
	now, err := run("cat-file", "blob", commit+":"+path)
	if err != nil {
		return false
	}
	if f.Kind == privateKey {
		return oldKeys[keyBlocks(now)[f.Line]]
	}
	before, err := run("cat-file", "blob", rev+":"+path)
	return err == nil && holds(before, block(now, f.Line, f.Line))
}

func hasMark(line string) bool {
	return strings.Contains(line, gitleaksMark) || strings.Contains(line, privguardMark)
}

// textScanner is gate's text rules, honouring no mark or every gitleaks:allow.
func textScanner(gate privguard.PushGate, noMarks bool) (*privguard.Scanner, error) {
	var terms []string
	if !gate.BuiltinOnly {
		var err error
		if terms, err = privguard.LoadTermsAll(gate.TermsPath, gate.ProjectTermsPath); err != nil {
			return nil, err
		}
	}
	return privguard.New(privguard.Config{Literals: terms, NoMarkers: noMarks, OwnSecrets: gate.OwnSecrets})
}

// MarkedText refuses text bound for GitHub (a pull request's, a merge message)
// that gate's rules match on a marked line: a mark in a text never counts.
func MarkedText(gate privguard.PushGate, text string) error {
	strict, err := textScanner(gate, true)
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
