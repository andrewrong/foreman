package privguard

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Placeholder replaces a line that holds something the owner must not see in
// a message (D-124 ④). It is owner-facing text, so it is Chinese.
const Placeholder = "[该行含敏感内容，已隐去]"

// maxTermsFile bounds the terms file; a list longer than this is a mistake.
const maxTermsFile = 1 << 20

// LoadTerms reads the project-local sensitive-terms list (config.yaml CF-13):
// one term or phrase per line, blank lines and lines starting with # ignored.
// A missing file is an empty list, not an error. The terms are owner data;
// nothing here logs or returns them in an error.
func LoadTerms(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("privguard: read terms file: %w", scrubPathErr(err))
	}
	if len(raw) > maxTermsFile {
		return nil, fmt.Errorf("privguard: terms file is over %d bytes", maxTermsFile)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out, nil
}

func scrubPathErr(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// LineRedactor replaces whole lines. A line is replaced when the P2 text
// rules or one of the owner's terms match it.
type LineRedactor struct{ sc *Scanner }

// NewLineRedactor compiles the default P2 rules plus terms (matched
// case-insensitively as whole words) and the exact own secrets, if any.
func NewLineRedactor(terms []string, own ...string) (*LineRedactor, error) {
	sc, err := New(Config{Literals: terms, OwnSecrets: own})
	if err != nil {
		return nil, err
	}
	return &LineRedactor{sc: sc}, nil
}

// Redact returns text with every hit line replaced by Placeholder, and the
// number of lines replaced. It never returns or logs the matched text. A nil
// receiver changes nothing.
func (r *LineRedactor) Redact(text string) (string, int) {
	if r == nil {
		return text, 0
	}
	lines := strings.Split(text, "\n")
	n := 0
	for i, line := range lines {
		if len(r.sc.hits(line)) > 0 {
			lines[i] = Placeholder
			n++
		}
	}
	return strings.Join(lines, "\n"), n
}
