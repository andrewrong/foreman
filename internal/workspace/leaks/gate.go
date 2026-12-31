package leaks

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/andrewrong/privguard"
)

// The stops of the privacy gate that privguard does not make and no setting
// turns off (D-708): a commit that hides text from the scanners, the bytes of
// files privguard does not read line by line, and word lists that are gone.

// Commits returns what is refused in the commits revs selects (rev-list
// arguments): control characters, headers foreman does not write and identities
// other than identities ("name <email>"; none: not compared) in the commit object, and
// credentials of a fixed shape and, unless gate is built-in only, listed words
// in the bytes a commit adds to a file holding a NUL byte, whatever its name.
func Commits(ctx context.Context, gate privguard.PushGate, identities []string, dir string, revs ...string) ([]privguard.Finding, error) {
	scanners, err := rawScanners(gate)
	if err != nil {
		return nil, err
	}
	list, err := gitBytes(ctx, dir, nil, append(append([]string{"rev-list", "--reverse", "--parents"}, revs...), "--")...)
	if err != nil {
		return nil, err
	}
	var out []privguard.Finding
	for _, line := range strings.Split(strings.TrimSpace(string(list)), "\n") {
		ids := strings.Fields(line)
		if len(ids) == 0 {
			continue
		}
		id, parents := ids[0], ids[1:]
		object, err := gitBytes(ctx, dir, nil, "cat-file", "commit", id)
		if err != nil {
			return nil, err
		}
		if kind := hidden(string(object), identities); kind != "" {
			out = append(out, privguard.Finding{Rule: privguard.RuleCommit, Kind: kind, File: "commit:" + id[:8]})
		}
		changed, err := changedBlobs(ctx, dir, id, parents)
		if err != nil {
			return nil, err
		}
		var shas []string
		for _, c := range changed {
			shas = append(append(shas, c.new), c.old...)
		}
		if len(shas) == 0 {
			continue
		}
		blobs, err := readBlobs(ctx, dir, shas) // one git call per commit
		if err != nil {
			return nil, err
		}
		for _, c := range changed {
			out = append(out, scanners.blob(c.path, blobs[:1+len(c.old)], id[:8])...)
			blobs = blobs[1+len(c.old):]
		}
	}
	return out, nil
}

// identLine is an author or committer header: the identity, then when.
var identLine = regexp.MustCompile(`^(?:author|committer) (.*) \d+ [+-]\d{4}$`)

// hidden is why the commit object holds text a reader or a scanner would miss:
// a control character (other than tab and line ends), a header foreman does not
// write (a signature and a mergetag are never scanned), or an identity that is
// not a configured one (the name in a noreply address is never scanned).
func hidden(object string, identities []string) string {
	text := strings.ReplaceAll(object, "\r\n", "\n")
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return "control-character"
	}
	head, _, _ := strings.Cut(text, "\n\n")
	for _, line := range strings.Split(strings.TrimRight(head, "\n"), "\n") {
		switch key, _, _ := strings.Cut(line, " "); key {
		case "tree", "parent":
		case "author", "committer":
			if m := identLine.FindStringSubmatch(line); len(identities) > 0 && (m == nil || !slices.Contains(identities, m[1])) {
				return "commit-identity"
			}
		default:
			return "commit-header"
		}
	}
	return ""
}

type change struct {
	path, new string
	old       []string
}

// changedBlobs lists the files of commit id that differ from every parent.
func changedBlobs(ctx context.Context, dir, id string, parents []string) ([]change, error) {
	if len(parents) == 0 {
		empty, err := gitBytes(ctx, dir, nil, "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return nil, err
		}
		parents = []string{strings.TrimSpace(string(empty))}
	}
	var out []change
	for i, parent := range parents {
		raw, err := gitBytes(ctx, dir, nil, "diff-tree", "-r", "-z", "--no-renames", "--diff-filter=AMT", parent, id, "--")
		if err != nil {
			return nil, err
		}
		seen := map[string]string{} // path: its blob in this parent
		var here []change
		fields := strings.Split(string(raw), "\x00")
		for j := 0; j+1 < len(fields); j += 2 {
			f := strings.Fields(fields[j]) // :oldmode newmode oldid newid status
			if len(f) < 5 || f[1] == "160000" {
				continue
			}
			old := f[2]
			if f[0] == ":160000" { // a submodule's id is no blob: the file is new
				old = strings.Repeat("0", len(old))
			}
			seen[fields[j+1]] = old
			here = append(here, change{path: fields[j+1], new: f[3], old: []string{old}})
		}
		if i == 0 {
			out = here
			continue
		}
		out = slices.DeleteFunc(out, func(c change) bool { _, ok := seen[c.path]; return !ok })
		for k := range out {
			out[k].old = append(out[k].old, seen[out[k].path])
		}
	}
	return out, nil
}

type raw struct{ secrets, words *privguard.Scanner }

func rawScanners(gate privguard.PushGate) (raw, error) {
	secrets, err := privguard.New(privguard.Config{SecretsOnly: true, NoMarkers: true, OwnSecrets: gate.OwnSecrets})
	if err != nil || gate.BuiltinOnly {
		return raw{secrets: secrets}, err
	}
	terms, err := privguard.LoadTermsAll(gate.TermsPath, gate.ProjectTermsPath)
	if err != nil {
		return raw{}, err
	}
	words, err := privguard.New(privguard.Config{Literals: terms, NoMarkers: true})
	return raw{secrets: secrets, words: words}, err
}

// blob scans the runs of text the new version of a binary file (blobs[0]) has
// and no parent's version (the rest) had.
func (s raw) blob(path string, blobs [][]byte, short string) []privguard.Finding {
	if bytes.IndexByte(blobs[0], 0) < 0 {
		return nil // without a NUL byte privguard reads the file line by line
	}
	had := map[string]bool{}
	for _, old := range blobs[1:] {
		for _, r := range textRuns(old) {
			had[r] = true
		}
	}
	text := strings.Join(slices.DeleteFunc(textRuns(blobs[0]), func(r string) bool { return had[r] }), "\n")
	found := s.secrets.ScanText(path, text)
	if s.words != nil {
		found = append(found, slices.DeleteFunc(s.words.ScanText(path, text), func(f privguard.Finding) bool { return f.Kind != "owner-literal" })...)
	}
	var out []privguard.Finding
	for _, f := range found {
		f.File, f.Line = s.secrets.Redact(path)+"@"+short, 0
		if s.words != nil {
			f.File = s.words.Redact(f.File)
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// textRuns splits b at control characters and bytes that are no UTF-8.
func textRuns(b []byte) []string {
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == utf8.RuneError || (unicode.IsControl(r) && r != '\t') })
}

// readBlobs returns the content of each id; a zero id (no earlier version) and
// a file over privguard's size limit, which the gate refuses anyway, are empty.
// Sizes are asked first, so that such a file is never read.
func readBlobs(ctx context.Context, dir string, ids []string) ([][]byte, error) {
	sizes, err := gitBytes(ctx, dir, strings.NewReader(strings.Join(ids, "\n")+"\n"), "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(sizes), "\n")
	var want []string
	var at []int
	for i, id := range ids {
		var f []string
		if i < len(lines) {
			f = strings.Fields(lines[i])
		}
		if len(f) != 3 { // "<id> missing"
			if strings.Trim(id, "0") == "" {
				continue
			}
			return nil, fmt.Errorf("privacy gate: blob %s is missing", id)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, fmt.Errorf("privacy gate: read blob: %w", err)
		}
		if size <= privguard.MaxFileBytes {
			want, at = append(want, id), append(at, i)
		}
	}
	blobs := make([][]byte, len(ids))
	if len(want) == 0 {
		return blobs, nil
	}
	out, err := gitBytes(ctx, dir, strings.NewReader(strings.Join(want, "\n")+"\n"), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(bytes.NewReader(out))
	for i, id := range want {
		head, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("privacy gate: read blob: %w", err)
		}
		f := strings.Fields(head)
		if len(f) != 3 {
			return nil, fmt.Errorf("privacy gate: blob %s is missing", id)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, fmt.Errorf("privacy gate: read blob: %w", err)
		}
		body := make([]byte, size+1)
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, fmt.Errorf("privacy gate: read blob: %w", err)
		}
		blobs[at[i]] = body[:size]
	}
	return blobs, nil
}

func gitBytes(ctx context.Context, dir string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Stdin = dir, stdin
	cmd.Env = append(privguard.ScrubbedGitEnv(), "GIT_NO_REPLACE_OBJECTS=1")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("privacy gate: git %s: %w", args[0], err)
	}
	return out, nil
}

// CheckLists stops a full gate whose word lists are not there: the global list
// must hold a word, and a project list that exists must be readable. The error
// names the file, never a path or a word. It is the environment's fault, not
// the change's.
func CheckLists(gate privguard.PushGate, project string) error {
	if gate.BuiltinOnly {
		return nil
	}
	if privguard.StateOfTerms(gate.TermsPath) != privguard.TermsFilled {
		return errors.New("privacy gate: the owner's global sensitive-terms list is missing, unreadable or empty (config/sensitive-terms.txt); nothing passed")
	}
	if startsWithBOM(gate.TermsPath) {
		return fmt.Errorf(bomRefusal, "config/sensitive-terms.txt")
	}
	if _, err := os.Stat(gate.ProjectTermsPath); gate.ProjectTermsPath == "" || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := privguard.LoadTermsAll(gate.ProjectTermsPath); err != nil {
		return fmt.Errorf("privacy gate: the word list config/projects/%s.terms.txt cannot be read; nothing passed", project)
	}
	if startsWithBOM(gate.ProjectTermsPath) {
		return fmt.Errorf(bomRefusal, "config/projects/"+project+".terms.txt")
	}
	return nil
}

// bomRefusal: privguard reads a byte order mark as part of the first word,
// which then matches nothing.
const bomRefusal = "privacy gate: the word list %s starts with a byte order mark, which loses its first word; nothing passed"

func startsWithBOM(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && bytes.HasPrefix(b, []byte("\ufeff"))
}

// textTimeLimit bounds the scan of one pull request text.
const textTimeLimit = time.Minute

// Checker is Inner followed by gitleaks, for text that is sent to GitHub.
type Checker struct {
	Inner   privguard.Checker
	Scanner Scanner
}

// Check implements privguard.Checker: a gitleaks finding sends nothing and is a
// *privguard.Refusal; any other error means the text could not be checked.
func (c Checker) Check(text string) (privguard.Checked, int, error) {
	out, n, err := privguard.CheckText(c.Inner, text)
	if err != nil {
		return privguard.Checked{}, 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), textTimeLimit) // real-clock: bounds an external program; Check has no context
	defer cancel()
	found, err := c.Scanner.Text(ctx, out.String())
	if err != nil {
		return privguard.Checked{}, 0, err
	}
	if len(found) > 0 {
		refused := &privguard.Refusal{Findings: []privguard.Finding{{Rule: "gitleaks", Kind: found[0].RuleID, Line: found[0].StartLine}}}
		return privguard.Checked{}, 0, fmt.Errorf("privacy gate: gitleaks rule %s matches the text, line %d; nothing sent: %w", found[0].RuleID, found[0].StartLine, refused)
	}
	return out, n, nil
}
