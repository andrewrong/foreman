package leaks

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/andrewrong/privguard"
)

// hiddenName stands for the part of a file name that is not shown.
const hiddenName = "[已隐去]"

// notOfKey is what is in neither a key, its name nor the sign between them. The
// generic rule wants a blank behind a key; in a file name anything may follow.
var notOfKey = regexp.MustCompile(`[^\w.=+/:,>| -]`)

// maskName is name without what sc's text rules match in it and without a
// generic key: from the folder or file that holds one, the rest is hidden, since
// a key may go on behind a slash (D-718).
func maskName(sc *privguard.Scanner, name string) string {
	name = sc.Redact(name)
	generic := func(s string) bool {
		s = strings.ReplaceAll(s, gitleaksMark, "")
		return len(sc.Advise("", s+"\n"+notOfKey.ReplaceAllString(s, " "))) > 0
	}
	parts := strings.Split(name, "/")
	if i := slices.IndexFunc(parts, generic); i >= 0 {
		return strings.Join(append(parts[:i], hiddenName), "/")
	}
	if generic(name) {
		return hiddenName
	}
	return name
}

// foundIn is the end of a finding's file: the commit and its last line.
var foundIn = regexp.MustCompile(`@[0-9a-f]{8}(?:\+\d+)?$`)

// shownNames writes the file names of one refusal for a person.
type shownNames struct {
	mask   func(string) string
	masked []string // real names, in the order they were met
}

// file is name on one line, not to be mistaken for another file's: masked names
// are numbered, and backslashes and what is not printable are escaped as in Go
// source.
func (s *shownNames) file(name string) string {
	shown := s.mask(name)
	number := ""
	if shown != name {
		if !slices.Contains(s.masked, name) {
			s.masked = append(s.masked, name)
		}
		number = fmt.Sprintf("（文件名已打码，第 %d 个）", slices.Index(s.masked, name)+1)
	}
	quoted := strconv.Quote(shown)
	return quoted[1:len(quoted)-1] + number
}

// finding is a finding's "file@commit" the same way.
func (s *shownNames) finding(file string) string {
	at := foundIn.FindString(file)
	return s.file(strings.TrimSuffix(file, at)) + at
}
