package privguard

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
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

// PushGate scans what a push would publish (D-126 1): the lines base..head
// adds and the metadata of every commit in the range, with P2/P4 plus the
// owner's terms list at TermsPath. Inline allow markers are honoured only for
// reasons registered in .privguard/allow.yaml as it is at base, so the code
// being pushed cannot exempt itself.
type PushGate struct{ TermsPath string }

// Check scans base..head in dir. It returns *Refusal when something matched
// and another error when the scan could not be done (an unreadable terms
// list, git failing); in both cases nothing may be pushed.
func (g PushGate) Check(ctx context.Context, dir, base, head string) error {
	terms, err := LoadTerms(g.TermsPath)
	if err != nil {
		return err
	}
	sc, err := New(Config{Literals: terms, AllowReasons: allowReasonsAt(ctx, dir, base)})
	if err != nil {
		return err
	}
	added, err := addedLines(ctx, dir, base, head)
	if err != nil {
		return err
	}
	var out []Finding
	for _, a := range added {
		out = append(out, sc.scanLine(a.file, a.line, a.text)...)
	}
	meta, err := sc.CheckRange(ctx, dir, base+".."+head)
	if err != nil {
		return err
	}
	if out = append(out, meta...); len(out) > 0 {
		return &Refusal{Findings: out}
	}
	return nil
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
			file = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(l, "+++ "), "b/"), "\t")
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
