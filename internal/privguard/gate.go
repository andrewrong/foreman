package privguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Refusal is the error of a gate that found something: the push must not
// happen. It carries findings only (file, line, rule, kind), never the matched
// text, so it is safe to log, store and show to the coder.
type Refusal struct{ Findings []Finding }

func (r *Refusal) Error() string {
	return fmt.Sprintf("privguard: push refused, %d finding(s)", len(r.Findings))
}

// Report is the finding text shown to the coder: one "file@commit:line: kind
// [rule]" line per finding and a short instruction. It holds no matched text.
func (r *Refusal) Report(what string) string {
	lines := []string{what + " refused by privguard: the changes hold something that must not be published; remove it (the matched text is not shown)"}
	seen := map[string]bool{}
	for _, f := range r.Findings {
		if l := f.String(); !seen[l] {
			seen[l] = true
			lines = append(lines, l)
		}
	}
	lines = append(lines, ImageNotes(r.Findings)...)
	if hints := hintLines(r.Findings); len(hints) > 0 {
		lines = append(lines, "What the rules match and how to fix it:")
		lines = append(lines, hints...)
	}
	if len(r.Findings) > 0 {
		lines = append(lines, "Every commit is scanned on its own: a later commit that deletes or edits the value does not clear a hit in an earlier commit. "+
			"Rewrite the offending commit (amend or squash, then force-push the foreman branch), or change the value itself.")
	}
	return strings.Join(lines, "\n")
}

// PushGate scans a commit range (D-126 1, D-131): every non-merge commit's
// added lines (P2 and the owner's terms list at TermsPath), the files it adds
// or changes (P3: type, size, binary), and every commit's metadata (P4). The
// same gate runs on a step before merge-back (check stage) and on the
// requirement branch before a push. Inline allow markers are honoured only for
// reasons registered in .privguard/allow.yaml as it is at base, so the code
// being scanned cannot exempt itself. A zero TermsPath is a configuration
// error, not "no terms".
type PushGate struct {
	TermsPath string
	// ProjectTermsPath is the project's own list (D-127 2); empty means none.
	// Its terms are added to those of TermsPath.
	ProjectTermsPath string
	// BuiltinOnly scans with the built-in rules only and needs no terms list:
	// the coder's own pre-submit run (D-242) must not read the owner's private
	// terms; the check stage runs the full gate.
	BuiltinOnly bool
	// OwnSecrets are values foreman holds; a commit that adds one is refused
	// (D-287). Never printed.
	OwnSecrets []string
	// Approved gives the project's approved images in force (D-636); nil: none.
	Approved func() []ApprovedImage
	// Warn receives the advisory findings as one text (no values); nil drops
	// them. They never refuse the push.
	Warn func(string)
}

// Check scans base..head in dir. It returns *Refusal when something matched
// and another error when the scan could not be done (an unreadable terms
// list, the repository failing); in both cases nothing may be pushed or merged.
func (g PushGate) Check(ctx context.Context, dir, base, head string) error {
	var terms []string
	if !g.BuiltinOnly {
		if g.TermsPath == "" {
			return errors.New("privguard: gate has no terms path configured")
		}
		var err error
		if terms, err = LoadTermsAll(g.TermsPath, g.ProjectTermsPath); err != nil {
			return err
		}
	}
	var approved []ApprovedImage
	if g.Approved != nil {
		approved = g.Approved()
	}
	sc, err := New(Config{Literals: terms, AllowReasons: allowReasonsAt(ctx, dir, base), OwnSecrets: g.OwnSecrets, Approved: approved})
	if err != nil {
		return err
	}
	known, err := typesAt(ctx, dir, base)
	if err != nil {
		return err
	}
	out, advice, err := sc.checkRevs(ctx, dir, known, base+".."+head)
	if err != nil {
		return err
	}
	if g.Warn != nil && len(advice) > 0 {
		g.Warn(AdviceText(advice))
	}
	if len(out) > 0 {
		return &Refusal{Findings: out}
	}
	return nil
}

// checkRevs scans every non-merge commit selected by revs (rev-list
// arguments) and the metadata of all of them. A root commit is compared with
// the empty tree, so "from the first commit" works.
func (sc *Scanner) checkRevs(ctx context.Context, dir string, known map[string]bool, revs ...string) (out, advice []Finding, err error) {
	args := append([]string{"rev-list", "--no-merges", "--reverse", "--parents"}, revs...)
	lines, err := gitOut(ctx, dir, append(args, "--")...)
	if err != nil {
		return nil, nil, err
	}
	for _, l := range strings.Split(string(lines), "\n") {
		ids := strings.Fields(l)
		if len(ids) == 0 {
			continue
		}
		parent := ""
		if len(ids) > 1 {
			parent = ids[1]
		} else if parent, err = emptyTree(ctx, dir); err != nil {
			return nil, nil, err
		}
		fs, adv, err := sc.scanCommit(ctx, dir, ids[0], parent, known)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, fs...)
		advice = append(advice, adv...)
	}
	meta, err := sc.CheckRange(ctx, dir, revs...)
	if err != nil {
		return nil, nil, err
	}
	return append(out, meta...), advice, nil
}

// emptyTree is the id of the empty tree in dir's object format.
func emptyTree(ctx context.Context, dir string) (string, error) {
	out, err := gitOut(ctx, dir, "hash-object", "-t", "tree", "--stdin")
	return strings.TrimSpace(string(out)), err
}

// scanCommit applies the text rules to the lines commit id adds relative to parent and P3 to the
// files it adds or changes. Findings are named path@<short id>.
func (sc *Scanner) scanCommit(ctx context.Context, dir, id, parent string, known map[string]bool) ([]Finding, []Finding, error) {
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	names, err := gitOut(ctx, dir, "-c", "core.quotepath=off", "diff", "--name-only", "-z", "--diff-filter=AM", "--no-renames", parent, id, "--")
	if err != nil {
		return nil, nil, err
	}
	// P3 first: a file refused as too large or binary is not read line by line
	// (it is refused anyway, and a huge line is slow to match).
	var out []Finding
	skip := map[string]bool{}
	for _, name := range strings.Split(string(names), "\x00") {
		if name == "" {
			continue
		}
		blob, err := gitOut(ctx, dir, "cat-file", "blob", id+":"+name)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range sc.checkFiles(name, blob, known) {
			if f.Kind == "too-large" || f.Kind == "binary" {
				skip[name] = true
			}
			f.File = name + "@" + short
			out = append(out, f)
		}
	}
	added, err := addedLines(ctx, dir, parent, id)
	if err != nil {
		return nil, nil, err
	}
	var advice []Finding
	for _, a := range added {
		if skip[a.file] {
			continue
		}
		at := a.file + "@" + short
		out = append(out, sc.scanLine(a.file, at, a.line, a.text)...)
		for _, adv := range sc.Advise(a.file, a.text) {
			adv.File, adv.Line = at, a.line
			advice = append(advice, adv)
		}
	}
	return out, advice, nil
}

// typesAt returns the file extensions (lower case, with the dot) and the base
// names of files without an extension tracked at base: the file types the
// project already has (D-131).
func typesAt(ctx context.Context, dir, base string) (map[string]bool, error) {
	raw, err := gitOut(ctx, dir, "-c", "core.quotepath=off", "ls-tree", "-r", "-z", "--name-only", base)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, name := range strings.Split(string(raw), "\x00") {
		if name == "" {
			continue
		}
		b := path.Base(name)
		if ext := strings.ToLower(path.Ext(b)); ext != "" && !forbiddenExts()[ext] {
			known[ext] = true
		} else if ext == "" {
			known[b] = true
		}
	}
	return known, nil
}

// allowReasonsAt reads the registered reason ids from base. Any failure means
// no reasons: the stricter reading.
func allowReasonsAt(ctx context.Context, dir, base string) []string {
	raw, err := gitOut(ctx, dir, "cat-file", "blob", base+":.privguard/allow.yaml")
	if err != nil {
		return nil
	}
	ids, err := ParseAllowReasons(raw)
	if err != nil {
		return nil
	}
	return ids
}

type addedLine struct {
	file string
	line int
	text string
}

var hunkRE = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// addedLines lists the lines added between base and head, with their line
// number in head. A removed line is never scanned: the gate is about what the
// push publishes.
func addedLines(ctx context.Context, dir, base, head string) ([]addedLine, error) {
	raw, err := gitOut(ctx, dir, "-c", "core.quotepath=off", "diff", "--no-color", "--no-ext-diff", "--no-textconv",
		"--no-renames", "--unified=0", "--src-prefix=a/", "--dst-prefix=b/", base, head, "--")
	if err != nil {
		return nil, err
	}
	var out []addedLine
	var file string
	inHunk := false
	next := 0
	for _, l := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			inHunk, file = false, ""
		case !inHunk && strings.HasPrefix(l, "+++ "):
			file = strings.TrimPrefix(diffName(strings.TrimPrefix(l, "+++ ")), "b/")
			if strings.HasPrefix(l, "+++ /dev/null") {
				file = ""
			}
		case hunkRE.MatchString(l):
			n, _ := strconv.Atoi(hunkRE.FindStringSubmatch(l)[1])
			inHunk, next = true, n
		case inHunk && strings.HasPrefix(l, "+"):
			if file != "" {
				out = append(out, addedLine{file: file, line: next, text: l[1:]})
			}
			next++
		}
	}
	return out, nil
}

// diffName is the name in a diff header line. Git C-quotes a name holding a
// quote, backslash or control byte, and ends one holding a space with a tab.
func diffName(s string) string {
	s = strings.TrimSuffix(s, "\t")
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return s
}

func gitOut(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = ScrubbedGitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("privguard: git failed: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// AdviceText is the text of advisory findings: one "file:line: kind" line
// each and a short note. It holds no matched text.
func AdviceText(advice []Finding) string {
	lines := []string{"privguard advisory (not blocking): a random-looking value follows a key/secret/token/password name; if it is a credential, remove it"}
	seen := map[string]bool{}
	for _, f := range advice {
		if l := f.String(); !seen[l] {
			seen[l] = true
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}
