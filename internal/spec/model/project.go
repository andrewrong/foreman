package model

import "strings"

// ProjectOf is the <project> of a requirement id "R-<project>-<n>" (also of a
// step, run or ask id that starts with one: it stops at the first "/"). It
// returns "" for anything else. The project is never stored apart from the id
// (D-100): the id is the only place it lives, so a query by project parses it.
func ProjectOf(id string) string {
	id, _, _ = strings.Cut(id, "/")
	s, ok := strings.CutPrefix(id, "R-")
	if !ok {
		return ""
	}
	i := strings.LastIndex(s, "-")
	if i <= 0 || i == len(s)-1 {
		return ""
	}
	for _, c := range s[i+1:] {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return s[:i]
}
