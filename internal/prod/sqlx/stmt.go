package sqlx

import (
	"fmt"
	"strings"
)

type stmtInfo struct {
	readQuery bool // exactly one statement, starting with SELECT or WITH
	returns   bool // the first keyword is one that returns rows
}

// inspect splits stmt at top-level semicolons, ignoring comments and quoted
// text, and classifies it by its first keyword.
func inspect(stmt string) (stmtInfo, error) {
	var code strings.Builder
	statements := 0
	pending := false // non-space text since the last semicolon
	for i := 0; i < len(stmt); {
		c := stmt[i]
		switch {
		case strings.HasPrefix(stmt[i:], "--"):
			i = skipTo(stmt, i, "\n")
			code.WriteByte(' ')
		case strings.HasPrefix(stmt[i:], "/*"):
			i = min(skipTo(stmt, i+2, "*/")+2, len(stmt))
			code.WriteByte(' ')
		case c == '\'' || c == '"' || c == '`':
			j := skipQuoted(stmt, i, c)
			code.WriteString(stmt[i:j])
			pending = true
			i = j
		case c == '$' && dollarEnd(stmt, i) > i:
			j := dollarEnd(stmt, i)
			code.WriteString(stmt[i:j])
			pending = true
			i = j
		case c == ';':
			if pending {
				statements++
			}
			pending = false
			code.WriteByte(' ')
			i++
		default:
			if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				pending = true
			}
			code.WriteByte(c)
			i++
		}
	}
	if pending {
		statements++
	}
	if statements == 0 {
		return stmtInfo{}, fmt.Errorf("%w: empty statement", ErrRejected)
	}
	first := strings.ToLower(firstWord(code.String()))
	var info stmtInfo
	switch first {
	case "select", "with", "values", "pragma", "explain", "show":
		info.returns = true
	}
	info.readQuery = statements == 1 && (first == "select" || first == "with")
	return info, nil
}

func firstWord(s string) string {
	s = strings.TrimLeft(s, " \t\r\n(")
	end := strings.IndexAny(s, " \t\r\n(")
	if end < 0 {
		return s
	}
	return s[:end]
}

// skipTo returns the index of end at or after from, or len(s) when absent.
func skipTo(s string, from int, end string) int {
	k := strings.Index(s[from:], end)
	if k < 0 {
		return len(s)
	}
	return from + k
}

// skipQuoted returns the index after the quoted text that starts at s[i]; a
// doubled quote character is an escaped quote.
func skipQuoted(s string, i int, q byte) int {
	for j := i + 1; j < len(s); j++ {
		if s[j] != q {
			continue
		}
		if j+1 < len(s) && s[j+1] == q {
			j++
			continue
		}
		return j + 1
	}
	return len(s)
}

// dollarEnd returns the index after a postgres dollar-quoted string that starts
// at s[i], or i when s[i] does not open one.
func dollarEnd(s string, i int) int {
	k := strings.IndexByte(s[i+1:], '$')
	if k < 0 {
		return i
	}
	tag := s[i : i+k+2]
	for _, r := range tag[1 : len(tag)-1] {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return i
		}
	}
	end := strings.Index(s[i+len(tag):], tag)
	if end < 0 {
		return len(s)
	}
	return i + len(tag) + end + len(tag)
}
