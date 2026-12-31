package leaks

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// trailingComment: privguard takes such a line whole as the word; only a line
// that starts with "#" is a comment to it. "C#" and "a#b" are words.
var trailingComment = regexp.MustCompile(`[\s\p{Z}]#`)

// ListProblems judges the list at path; a missing list has none. An error means
// the list cannot be read.
func ListProblems(path string) ([]ListProblem, error) {
	if _, err := privguard.LoadTerms(path); err != nil {
		return nil, err // the library's size bound; its errors name no path
	}
	body, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("privacy gate: a word list cannot be read")
	}
	var out []ListProblem
	for i, line := range strings.Split(string(body), "\n") {
		before := len(out)
		add := func(bad bool, kind string) {
			if bad {
				out = append(out, ListProblem{Line: i + 1, Kind: kind})
			}
		}
		add(strings.Contains(line, "\ufeff") || i == 0 && (strings.HasPrefix(line, "\xff\xfe") || strings.HasPrefix(line, "\xfe\xff")), "byte order mark")
		add(!utf8.ValidString(line), "bytes that are no UTF-8")
		add(strings.IndexByte(line, 0) >= 0, "NUL byte")
		add(strings.Contains(strings.TrimRight(line, "\r"), "\r"), "carriage return without line feed")
		word := strings.TrimSpace(line)
		if len(out) > before || word == "" || strings.HasPrefix(word, "#") {
			continue
		}
		add(trailingComment.MatchString(word), "comment after the word")
		add(!slices.ContainsFunc([]rune(word), func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }), "no visible character")
	}
	return out, nil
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
