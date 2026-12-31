package leaks

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/andrewrong/privguard"
)

// Files with a NUL byte, which neither privguard nor gitleaks' history scan
// reads line by line (D-708, D-714).

// wideRuns is the ASCII text b holds as UTF-16, little or big endian. Text in
// other scripts is not read out of UTF-16.
func wideRuns(b []byte) []string {
	var out []string
	for _, re := range []*regexp.Regexp{wideLittle(), wideBig()} {
		for _, m := range re.FindAll(b, -1) {
			out = append(out, string(bytes.ReplaceAll(m, []byte{0}, nil)))
		}
	}
	return out
}

func wideLittle() *regexp.Regexp { return regexp.MustCompile(`(?:[\t\x20-\x7e]\x00){4,}`) }

func wideBig() *regexp.Regexp { return regexp.MustCompile(`(?:\x00[\t\x20-\x7e]){4,}`) }

// newText is the runs of text the new version of a binary file (blobs[0]) has
// and no parent's version (the rest) had; "" for a file without a NUL byte.
func newText(blobs [][]byte) string {
	if bytes.IndexByte(blobs[0], 0) < 0 {
		return ""
	}
	had := map[string]bool{}
	for _, old := range blobs[1:] {
		for _, r := range textRuns(old) {
			had[r] = true
		}
	}
	return strings.Join(slices.DeleteFunc(textRuns(blobs[0]), func(r string) bool { return had[r] }), "\n")
}

// assets is what gitleaks finds in the text the commits add to files with a
// NUL byte, which `gitleaks git` skips.
func (s leakScan) assets(commits []string) ([]privguard.Finding, error) {
	dir := filepath.Join(s.scratch, "assets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var where []string // by file name in dir
	for _, id := range commits {
		ids, err := s.git(s.gitDir, "rev-list", "--parents", "-n", "1", id)
		if err != nil {
			return nil, err
		}
		changed, err := changedBlobs(s.ctx, s.gitDir, id, strings.Fields(ids)[1:])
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
		blobs, err := readBlobs(s.ctx, s.gitDir, shas)
		if err != nil {
			return nil, err
		}
		for _, c := range changed {
			text := newText(blobs[:1+len(c.old)])
			blobs = blobs[1+len(c.old):]
			if text == "" {
				continue
			}
			// The leading line end keeps gitleaks from taking the text for a
			// program or a document by its first bytes and skipping it.
			if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(len(where))), []byte("\n"+text+"\n"), 0o600); err != nil {
				return nil, err
			}
			where = append(where, c.path+"@"+id[:8])
		}
	}
	if len(where) == 0 {
		return nil, nil
	}
	found, err := s.run([]string{"dir"}, dir)
	if err != nil {
		return nil, err
	}
	var out []privguard.Finding
	for _, f := range found {
		n, err := strconv.Atoi(filepath.Base(f.File))
		if err != nil || n < 0 || n >= len(where) {
			return nil, fmt.Errorf("gitleaks %s gate could not run, nothing passed: a finding in no scanned file", Version)
		}
		out = append(out, privguard.Finding{Rule: "gitleaks", Kind: f.RuleID, File: where[n]})
	}
	return out, nil
}
