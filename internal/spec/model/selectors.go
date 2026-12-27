package model

import "strings"

// Acceptance selectors (D-272, D-302): the tests a verify=command item selects,
// read from the command line without running anything.

// goRunNames are the test names required by the -run patterns of the go test
// commands in cmd: anchors, groups and /subtest parts removed.
func goRunNames(cmd string) []string {
	var out []string
	for _, p := range GoRunPatterns(cmd) {
		out = append(out, strings.Trim(p, "^$"))
	}
	return out
}

// GoRunPatterns are the top-level test patterns (anchors kept) of every
// `go test -run` in cmd, one per `|` alternative, groups expanded.
func GoRunPatterns(cmd string) []string {
	var out []string
	for _, seg := range shellSegments(cmd) {
		toks := shellWords(seg)
		for len(toks) > 0 && strings.Contains(toks[0], "=") && !strings.HasPrefix(toks[0], "-") {
			toks = toks[1:] // VAR=value prefix
		}
		if len(toks) < 2 || toks[0] != "go" || toks[1] != "test" {
			continue
		}
		for i := 2; i < len(toks); i++ {
			var val string
			switch t := strings.TrimLeft(toks[i], "-"); {
			case len(toks[i]) < 2 || toks[i][0] != '-':
				continue
			case t == "run" && i+1 < len(toks):
				val = toks[i+1]
				i++
			case strings.HasPrefix(t, "run="):
				val = t[len("run="):]
			default:
				continue
			}
			top := splitTop(val, '/')[0]
			for _, alt := range splitTop(top, '|') {
				out = append(out, expandGroup(alt)...)
			}
		}
	}
	return out
}

// expandGroup turns an alternative wrapped in one group, `^(A|B)$`, into its
// members with the outer anchors applied; anything else is returned as it is.
func expandGroup(alt string) []string {
	pre, body, post := "", alt, ""
	if strings.HasPrefix(body, "^") {
		pre, body = "^", body[1:]
	}
	if strings.HasSuffix(body, "$") && !strings.HasSuffix(body, `\$`) {
		post, body = "$", body[:len(body)-1]
	}
	if strings.HasPrefix(body, "(") && strings.HasSuffix(body, ")") && len(splitTop(body, '|')) == 1 {
		inner := body[1 : len(body)-1]
		if parts := splitTop(inner, '|'); len(parts) > 1 && strings.Join(parts, "|") == inner && balanced(inner) {
			var out []string
			for _, p := range parts {
				out = append(out, expandGroup(pre+p+post)...)
			}
			return out
		}
	}
	return []string{alt}
}

func balanced(s string) bool {
	d := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			d++
		case ')':
			if d--; d < 0 {
				return false
			}
		}
	}
	return d == 0
}

// splitTop splits s at sep outside parentheses, brackets and escapes.
func splitTop(s string, sep byte) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == '(' || c == '[':
			depth++
		case (c == ')' || c == ']') && depth > 0:
			depth--
		case c == sep && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// shellSegments splits a command line at unquoted ; & | and newlines.
func shellSegments(cmd string) []string {
	var segs []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
			cur.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
			cur.WriteByte(c)
		case c == ';' || c == '&' || c == '|' || c == '\n':
			segs = append(segs, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return append(segs, cur.String())
}

// shellWords splits one command at blanks, removing the quotes around words.
func shellWords(seg string) []string {
	var words []string
	var cur strings.Builder
	var quote byte
	in := false
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == ' ' || c == '\t':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if in {
		words = append(words, cur.String())
	}
	return words
}

// SelectedTests are the test names the acceptance command selects: go test
// -run names, then pytest -k terms, explicit pytest ids (file::test) and
// vitest or jest name patterns (D-644). A selector that cannot be read yields
// nothing (D-302).
func SelectedTests(cmd string) []string {
	out := goRunNames(cmd)
	if k := PytestK(cmd); k != "" {
		for _, f := range strings.FieldsFunc(k, func(r rune) bool { return r == ' ' || r == '(' || r == ')' }) {
			if f != "and" && f != "or" && f != "not" {
				out = append(out, f)
			}
		}
	}
	for _, seg := range shellSegments(cmd) {
		for _, w := range shellWords(seg) {
			if i := strings.LastIndex(w, "::"); i >= 0 && !strings.HasPrefix(w, "-") {
				out = append(out, strings.SplitN(w[i+2:], "[", 2)[0])
			}
		}
	}
	return append(out, jsNamePatterns(cmd)...)
}

// PytestK is the -k expression of the first pytest command in cmd, or "".
func PytestK(cmd string) string {
	for _, seg := range shellSegments(cmd) {
		toks := shellWords(seg)
		if len(toks) > 0 && (toks[0] == "pytest" || toks[0] == "py.test" || (len(toks) > 2 && toks[1] == "-m" && toks[2] == "pytest")) {
			for j := 1; j+1 < len(toks); j++ {
				if toks[j] == "-k" {
					return toks[j+1]
				}
			}
		}
	}
	return ""
}
