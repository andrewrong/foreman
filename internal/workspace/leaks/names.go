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

var (
	// notOfKey is what is in neither a key, its name nor the sign between them. The
	// rules want a blank behind a key; in a file name anything may follow.
	notOfKey = regexp.MustCompile(`[^\w.=+/:,>| -]`)
	notWord  = regexp.MustCompile(`[^\w-]`)
	// keyName is a word that names a secret, and what stands for "=" behind it.
	keyName = regexp.MustCompile(`(?i)(key|secret|token|passwd|password|credential)s?[-_./ ]+`)
	// oneKind is a run of one kind longer than the words of ordinary names.
	oneKind = regexp.MustCompile(`[a-z]{28}|[A-Z]{28}|[0-9]{20}`)
)

// maskName is name as a person may see it (D-718, D-721): from the first folder
// or file in which sc's text rules, its generic key rule or random find
// something, the rest is hidden, since a key may go on behind a slash.
func maskName(sc *privguard.Scanner, name string) string {
	suspicious := func(s string) bool {
		s = strings.ReplaceAll(s, gitleaksMark, "")
		return len(sc.ScanText("", s+"\n"+notWord.ReplaceAllString(s, " "))) > 0 ||
			len(sc.Advise("", s+"\n"+notOfKey.ReplaceAllString(s, " ")+"\n"+keyName.ReplaceAllString(s, "$1 = ")+" ")) > 0
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if random(part) || suspicious(strings.Join(parts[max(0, i-1):i+1], "/")) {
			return strings.Join(append(parts[:i:i], hiddenName), "/")
		}
	}
	if suspicious(name) {
		return hiddenName
	}
	return name
}

// random reports whether 16 letters and digits of s in a row, signs between them
// left out, change between lower case, upper case and digits as often as a key
// does. The small letter behind a capital is no change: words start like that.
func random(s string) bool {
	const window, most = 16, 4
	var changes []int
	n, before := 0, byte(0)
	for i := range len(s) {
		var kind byte
		switch c := s[i]; {
		case c >= 'a' && c <= 'z':
			kind = 'a'
		case c >= 'A' && c <= 'Z':
			kind = 'A'
		case c >= '0' && c <= '9':
			kind = '0'
		default:
			before = 0
			continue
		}
		change := 0
		if before != 0 && kind != before && (before != 'A' || kind != 'a') {
			change = 1
		}
		before = kind
		changes = append(changes, change)
		n += change
		if len(changes) > window {
			n -= changes[len(changes)-window-1]
		}
		if len(changes) >= window && n > most {
			return true
		}
	}
	return oneKind.MatchString(s)
}

// foundIn is the end of a finding's file: the commit and its last line.
var foundIn = regexp.MustCompile(`@[0-9a-f]{8}(?:\+\d+)?$`)

// aCommit is where privguard found something in a commit itself: no file name.
var aCommit = regexp.MustCompile(`^commit:[0-9a-f]+(?: message)?$`)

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
	if aCommit.MatchString(file) {
		return file
	}
	at := foundIn.FindString(file)
	return s.file(strings.TrimSuffix(file, at)) + at
}
