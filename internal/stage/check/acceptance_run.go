package check

import (
	"regexp"
	"strings"
)

// A `go test -run <pattern>` that matches no test prints "no tests to run" and
// exits 0, so an acceptance item naming a test the coder never wrote passed
// vacuously (D-272). The check stage therefore reads which tests the command
// ran (go test -v prints "=== RUN" for each) and fails the item when a name of
// the -run pattern ran in no package.

var (
	goTestWord = regexp.MustCompile(`\bgo test\b`)
	runLine    = regexp.MustCompile(`(?m)^=== RUN\s+(\S+)`)
	runJSON    = regexp.MustCompile(`"Action":"run"[^\n]*?"Test":"([^"]+)"`)
)

// withVerboseTests makes every `go test` of the command print its test runs.
func withVerboseTests(cmd string) string { return goTestWord.ReplaceAllString(cmd, "go test -v") }

// ranTests are the top-level tests that started in a go test log (-v or -json).
func ranTests(log string) map[string]bool {
	ran := map[string]bool{}
	for _, re := range []*regexp.Regexp{runLine, runJSON} {
		for _, m := range re.FindAllStringSubmatch(log, -1) {
			ran[strings.SplitN(m[1], "/", 2)[0]] = true
		}
	}
	return ran
}

// missingTests are the names of the command's -run patterns that no test in
// the log matched, in the order the command names them.
func missingTests(cmd, log string) []string {
	ran := ranTests(log)
	var miss []string
	for _, p := range runPatterns(cmd) {
		re, err := regexp.Compile(p)
		found := false
		for n := range ran {
			if (err == nil && re.MatchString(n)) || (err != nil && strings.Contains(n, p)) {
				found = true
				break
			}
		}
		if !found {
			miss = append(miss, strings.Trim(p, "^$"))
		}
	}
	return miss
}

// runNames are the test names required by the -run patterns of the go test
// commands in cmd: anchors, groups and /subtest parts removed.
func runNames(cmd string) []string {
	var out []string
	for _, p := range runPatterns(cmd) {
		out = append(out, strings.Trim(p, "^$"))
	}
	return out
}

// runPatterns are the top-level test patterns (anchors kept) of every
// `go test -run` in cmd, one per `|` alternative, groups expanded.
func runPatterns(cmd string) []string {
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
