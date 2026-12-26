package privguard

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The password rule (D-635): a password written into code is a blocking
// finding in every scanned text, whatever the file's name. It is not an entropy
// rule: any literal of minPassword characters counts unless it is visibly not
// a password (a reference, a placeholder, text for people).

const (
	passwordKind = "password-literal" // privguard:allow rule-definition
	minPassword  = 8
)

// passwordRE is "name [type] op literal". Submatch 1 is the identifier or key;
// submatches 2 to 4 are the content of a double, single or back quoted literal.
var passwordRE = regexp.MustCompile(
	`([\w-]*(?i:passw(?:or)?d|pwd)[\w-]*)["'\x60]?\]?` +
		`(?:\s*:\s*&?(?:string|str|String)\b|\s+\*?string\b)?` +
		`\s*(?::=|=>|=|:)\s*(?:[rRbBuUfF]{1,2}|@)?` +
		`(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|\x60([^\x60]*)\x60)`)

func passwordRule() rule {
	return rule{rule: RuleSecrets, kind: passwordKind, secret: true, markable: true, re: passwordRE,
		pre: func(s string) bool {
			s = strings.ToLower(s)
			return strings.Contains(s, "passw") || strings.Contains(s, "pwd")
		},
		span: passwordSpan}
}

// passwordSpan is the span of the literal of one passwordRE match m, and
// whether it is a password written out.
func passwordSpan(line string, m []int) (int, int, bool) {
	for g := 4; g+1 < len(m); g += 2 {
		if s, e := m[g], m[g+1]; s >= 0 {
			return s, e, passwordLiteral(line[m[2]:m[3]], line[s:e])
		}
	}
	return 0, 0, false
}

func passwordLiteral(name, value string) bool {
	if !strings.Contains(strings.ToLower(name), "passw") {
		// pwd must be a word of the identifier (not cwd, OLDPWD), and a
		// "pwd" holding a path is a working directory.
		if !slices.ContainsFunc(identWords(name), func(w string) bool { return strings.EqualFold(w, "pwd") }) {
			return false
		}
		for _, p := range []string{"/", "./", "../", "~/"} {
			if strings.HasPrefix(value, p) {
				return false
			}
		}
	}
	return utf8.RuneCountInString(value) >= minPassword && !forPeople(value) && !placeholder(value) && !reference(value)
}

// identWords splits an identifier at "_", "-", digits and camel-case humps.
func identWords(name string) []string {
	var words []string
	rs := []rune(name)
	start := 0
	for i := 0; i <= len(rs); i++ {
		switch {
		case i == len(rs) || !unicode.IsLetter(rs[i]):
			words, start = append(words, string(rs[start:i])), i+1
		case i > start && unicode.IsUpper(rs[i]) &&
			(unicode.IsLower(rs[i-1]) || i+1 < len(rs) && unicode.IsLower(rs[i+1])):
			words, start = append(words, string(rs[start:i])), i
		}
	}
	return words
}

// forPeople: a label or message, not a password: it holds a space, or is
// written in a script that does not separate words with spaces.
func forPeople(v string) bool {
	return strings.ContainsFunc(v, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	})
}

// placeholder is the list of spec/design/privguard.yaml P1.
func placeholder(v string) bool {
	switch strings.ToLower(v) {
	case "changeme", "change-me", "change_me", "yourpassword", "your-password", "your_password":
		return true
	}
	first, _ := utf8.DecodeRuneInString(v)
	return strings.Trim(v, string(first)) == "" || strings.HasPrefix(v, "[redacted:")
}

var (
	bareVarRE = regexp.MustCompile(`^\$[A-Za-z_]\w*$`)
	refRE     = regexp.MustCompile(`\$\{[^{}]*\}|\$\([^()]*\)|\{\{.*?\}\}|\{[A-Za-z_][\w.\[\]]*\}|<[^<>]*>|` +
		`%\([A-Za-z_]\w*\)s|%[A-Z_][A-Z0-9_]*%|%[-+#0-9.]*[sdvqx]`)
)

// reference: the value is made of references only, with nothing but separators
// between them.
func reference(v string) bool {
	if bareVarRE.MatchString(v) {
		return true
	}
	rest := refRE.ReplaceAllString(v, "")
	return rest != v && !strings.ContainsFunc(rest, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}
