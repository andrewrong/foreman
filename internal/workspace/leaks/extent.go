package leaks

import (
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/privguard"
)

// What an approval covers when a rule's match stops before the content does
// (D-721): privguard finds a private key by its first line, gitleaks stops at
// the first "KEY-----", and at the first value of a Kubernetes secret or of a
// curl command.

// privateKey is the kind of that finding in both scanners.
const privateKey = "private-key"

var (
	// keyMarker is a first or last line of a key block, whole or broken.
	keyMarker = regexp.MustCompile(`(?i)-----(BEGIN|END)([ A-Z0-9_-]{0,100}?KEY(?: BLOCK)?)-----|KEY(?: BLOCK)?-----`)
	// keyText is a run of characters no code or prose has: the text of a key.
	keyText = regexp.MustCompile(`[A-Za-z0-9+/=]{32}`)
	keyLine = regexp.MustCompile("^[\\s\"'`]*[A-Za-z0-9+/=]{32,}(?:\\\\n)?[\"'`+,;\\s]*$")
)

// extent is the last line of the content that a finding of kind at start..end
// of lines (1-based) is about. known is false for a private key whose end
// cannot be told; last is then a guess.
func extent(lines []string, kind string, start, end int) (last int, known bool) {
	last = max(start, end)
	if start < 1 || last > len(lines) {
		return last, true
	}
	switch {
	case kind == privateKey:
		if whole, ok := keyEnd(lines, start, last); ok {
			return whole, true
		}
		return keyGuess(lines, start), false
	case kind == "kubernetes-secret-yaml": // to the end of the document
		for last < len(lines) && !strings.HasPrefix(lines[last], "---") {
			last++
		}
	case strings.HasPrefix(kind, "curl-auth"): // to the end of the command
		for last < len(lines) && strings.HasSuffix(strings.TrimRight(lines[last-1], " \t\r"), `\`) {
			last++
		}
	}
	return last, true
}

// keyEnd is the line at or after least on which every key block begun since
// start has ended with the END line of its own type, and no key text goes on.
func keyEnd(lines []string, start, least int) (int, bool) {
	open := ""
	for i := start; i <= len(lines); i++ {
		for _, m := range keyMarker.FindAllStringSubmatch(lines[i-1], -1) {
			switch word := strings.ToUpper(m[1]); {
			case open == "" && word == "BEGIN":
				open = m[2]
			case open != "" && word == "END" && strings.EqualFold(m[2], open):
				open = ""
			default:
				return 0, false
			}
		}
		if open == "" && i >= least {
			return i, !goesOn(lines[i:])
		}
	}
	return 0, false
}

// goesOn reports whether the next line that is not blank is more of a key.
func goesOn(rest []string) bool {
	i := slices.IndexFunc(rest, func(l string) bool { return strings.TrimSpace(l) != "" })
	return i >= 0 && (keyLine.MatchString(rest[i]) || keyMarker.MatchString(rest[i]) && !beginsKey(rest[i]))
}

// beginsKey reports whether line's first key marker is a BEGIN.
func beginsKey(line string) bool {
	m := keyMarker.FindStringSubmatch(line)
	return m != nil && strings.EqualFold(m[1], "BEGIN")
}

// keyGuess is where a key without an end probably stops: before the next BEGIN
// or a blank line that no key text follows.
func keyGuess(lines []string, start int) int {
	last := start
	for last < len(lines) && !beginsKey(lines[last]) && (strings.TrimSpace(lines[last]) != "" || goesOn(lines[last:])) {
		last++
	}
	return last
}

// changedKeys are the marked first lines of private keys in lines that are not
// in added, while key text below them is: the scanners look at added lines only.
func changedKeys(lines []string, added []privguard.CommittedLine) []privguard.CommittedLine {
	var out []privguard.CommittedLine
	for i, text := range lines {
		start := i + 1
		if !hasMark(text) || !beginsKey(text) ||
			slices.ContainsFunc(added, func(a privguard.CommittedLine) bool { return a.Number == start }) {
			continue
		}
		last, known := extent(lines, privateKey, start, start)
		if slices.ContainsFunc(added, func(a privguard.CommittedLine) bool {
			return a.Number > start && a.Number <= last && (known || keyText.MatchString(a.Text))
		}) {
			out = append(out, privguard.CommittedLine{Number: start, Text: text})
		}
	}
	return out
}
