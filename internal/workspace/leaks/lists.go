package leaks

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/andrewrong/privguard"
)

// The word lists as the privacy gate takes them (D-708, D-714): privguard
// panics on bytes that are no UTF-8 and reads some other lists as words that
// match nothing, so a list is judged here before the library sees it.

// ListProblem is why a line of a word list cannot be used. It never holds the
// line's text.
type ListProblem struct {
	Line int
	Kind string
}

// Lines that match only a text with the same note, quotes, comma or dash around
// the word (D-714, D-718): privguard takes a line as the word, without a note
// that a "#" after a blank starts (D-723). "C#", "a#b" and "https://x" are words.
var (
	note          = regexp.MustCompile(`[\s\v\p{Z}\x{85}]+#.*$`)
	comment       = regexp.MustCompile(`[\s\p{Z}]//`)
	quotedWord    = regexp.MustCompile("^(?:\".*\"|'.*'|`.*`|\u201c.*\u201d|\u2018.*\u2019)$")
	trailingComma = regexp.MustCompile(`[,\x{ff0c}]$`)
	bullet        = regexp.MustCompile(`^[-*\x{2022}][\s\p{Z}]`)
)

// ListProblems judges the list at path; a missing list has none. An error means
// the list cannot be read.
func ListProblems(path string) ([]ListProblem, error) {
	problems, _, err := judgeList(path)
	return problems, err
}

// ListWarnings are the lines of the list at path that can be a word but
// probably match less than meant (D-718). They stop nothing.
func ListWarnings(path string) ([]ListProblem, error) {
	_, warnings, err := judgeList(path)
	return warnings, err
}

func judgeList(path string) (problems, warnings []ListProblem, err error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, errors.New("privacy gate: a word list cannot be read")
	}
	for i, line := range strings.Split(string(body), "\n") {
		before := len(problems)
		add := func(bad bool, kind string) {
			if bad {
				problems = append(problems, ListProblem{Line: i + 1, Kind: kind})
			}
		}
		add(strings.Contains(line, "\ufeff") || i == 0 && (strings.HasPrefix(line, "\xff\xfe") || strings.HasPrefix(line, "\xfe\xff")), "byte order mark")
		add(!utf8.ValidString(line), "bytes that are no UTF-8")
		add(strings.IndexByte(line, 0) >= 0, "NUL byte")
		add(strings.Contains(strings.TrimRight(line, "\r"), "\r"), "carriage return without line feed")
		word := strings.TrimSpace(note.ReplaceAllString(line, ""))
		if len(problems) > before || word == "" || strings.HasPrefix(word, "#") {
			continue
		}
		if !strings.ContainsFunc(word, func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }) {
			add(true, "no visible character")
			continue
		}
		add(comment.MatchString(word), "comment after the word")
		add(quotedWord.MatchString(word), "quoted word")
		add(trailingComma.MatchString(word), "comma after the word")
		add(bullet.MatchString(word), "list bullet before the word")
		add(strings.ContainsFunc(word, func(r rune) bool { return unicode.Is(unicode.Cf, r) && !joiner(r) }), "invisible character in the word")
		add(strings.ContainsFunc(word, func(r rune) bool { return unicode.IsControl(r) && r != '\t' || r == '\u2028' || r == '\u2029' }), "control character or line separator in the word")
		if len(problems) == before {
			for _, kind := range suspicions(word) {
				warnings = append(warnings, ListProblem{Line: i + 1, Kind: kind})
			}
		}
	}
	if len(problems) == 0 { // the library's own bounds; its errors name no line
		_, err = privguard.LoadTerms(path)
	}
	return problems, warnings, err
}

// joiner reports the two invisible characters some scripts spell words with.
func joiner(r rune) bool { return r == '\u200c' || r == '\u200d' }

// suspicions is why word, which may be meant as it is, may match nothing.
func suspicions(word string) []string {
	var out []string
	add := func(odd bool, kind string) {
		if odd {
			out = append(out, kind)
		}
	}
	add(strings.Contains(strings.TrimRight(word, "#"), "#"), "# inside the word, not a comment")
	add(strings.Contains(word, " ;"), "; inside the word, not a comment")
	add(strings.ContainsFunc(word, func(r rune) bool {
		return r >= '\uff01' && r <= '\uff5e' && (unicode.IsLetter(r) || unicode.IsDigit(r))
	}), "full-width letter or digit")
	add(strings.ContainsFunc(word, func(r rune) bool { return r >= '\u0300' && r <= '\u036f' }), "combining accent")
	add(strings.ContainsFunc(word, joiner), "invisible character in the word")
	return out
}

// listName is how a list is named to a person: without the home's path.
func listName(path string) string {
	if filepath.Base(filepath.Dir(path)) == "projects" {
		return "config/projects/" + filepath.Base(path)
	}
	return "config/" + filepath.Base(path)
}

func unusable(name string, p ListProblem) error {
	return fmt.Errorf("privacy gate: the word list %s cannot be used (line %d: %s); nothing passed", name, p.Line, p.Kind)
}

// LoadTerms is the words of the lists at paths, refusing a list with a problem.
// "" and a missing list hold no words.
func LoadTerms(paths ...string) ([]string, error) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		problems, err := ListProblems(p)
		if err != nil {
			return nil, err
		}
		if len(problems) > 0 {
			return nil, unusable(listName(p), problems[0])
		}
	}
	return privguard.LoadTermsAll(paths...)
}

// Safely runs a call into privguard, turning a panic into an error. The panic's
// value is dropped: it may quote a list or what was being scanned.
func Safely(call func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("privacy gate: the word lists or the text cannot be used: panic in the privguard library; nothing passed")
		}
	}()
	return call()
}

// CheckLists stops a full gate whose word lists cannot be used: the global list
// must hold a word, a project list that exists must be readable, and neither
// may have a problem. The error names the file, never a path or a word. It is
// the environment's fault, not the change's.
func CheckLists(gate privguard.PushGate, project string) error {
	if gate.BuiltinOnly {
		return nil
	}
	const global = "config/sensitive-terms.txt"
	if problems, err := ListProblems(gate.TermsPath); err == nil && len(problems) > 0 {
		return unusable(global, problems[0])
	}
	if privguard.StateOfTerms(gate.TermsPath) != privguard.TermsFilled {
		return errors.New("privacy gate: the owner's global sensitive-terms list is missing, unreadable or empty (" + global + "); nothing passed")
	}
	if _, err := os.Stat(gate.ProjectTermsPath); gate.ProjectTermsPath == "" || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	name := "config/projects/" + project + ".terms.txt"
	problems, err := ListProblems(gate.ProjectTermsPath)
	if err != nil {
		return fmt.Errorf("privacy gate: the word list %s cannot be read; nothing passed", name)
	}
	if len(problems) > 0 {
		return unusable(name, problems[0])
	}
	return nil
}

// NewScanner is privguard.New, a panic of it an error.
func NewScanner(cfg privguard.Config) (sc *privguard.Scanner, err error) {
	err = Safely(func() (failed error) {
		sc, failed = privguard.New(cfg)
		return failed
	})
	return sc, err
}
