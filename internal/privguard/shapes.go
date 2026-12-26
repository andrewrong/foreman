package privguard

import (
	"net/netip"
	"regexp"
	"strings"
	"unicode"
)

// The D-637 filters: shapes that only look like a private value. Each one is
// narrow, so that whatever could carry a real value stays a hit.

// notZeroChatID drops the numeric bound "-100" followed by zeros only, which
// no chat has as its id.
func notZeroChatID(line string, s, e int) bool {
	return strings.Trim(line[s+len("-100"):e], "0") != ""
}

func letterOrDigit(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// namedPath keeps an abs-path match that names something after its prefix: a
// bare or elided prefix ("...") identifies nobody. A name quoted after the
// prefix (nextNameRE) counts.
func namedPath(prefix *regexp.Regexp) func(string, int, int) bool {
	return func(line string, s, e int) bool {
		rest := prefix.ReplaceAllString(line[s:e], "")
		return strings.IndexFunc(rest, letterOrDigit) >= 0 || nextNameRE.MatchString(line[e:])
	}
}

// nextNameRE is a name just past a match that stopped at a quote: quoted as a
// shell writes it, or in the string literal concatenated next.
var nextNameRE = regexp.MustCompile(`^(?:["'\x60]\s*\+\s*["'\x60]|["'])[._-]*[\p{L}\p{N}]`)

// variableRE is a url password that is nothing but names concatenated between
// two string literals ("+pw+"): no literal is part of it.
var variableRE = regexp.MustCompile(`^["'\x60](?:\+[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*)+\+["'\x60]$`)

func onlyVariables(pw string) bool {
	return variableRE.MatchString(pw) && pw[0] == pw[len(pw)-1]
}

// joinRE is the seam between two adjacent string literals.
var joinRE = regexp.MustCompile(`"\s*\+\s*"|'\s*\+\s*'|\x60\s*\+\s*\x60`)

// joinHost joins the literals of a host that starts in the literal after the
// "@" (`"@"+"host"`). rest is returned as is when it does not start at such a
// seam.
func joinHost(rest string) (string, bool) {
	if m := joinRE.FindStringIndex(rest); m == nil || m[0] != 0 {
		return rest, false
	}
	return joinRE.ReplaceAllString(rest, ""), true
}

// concatenates reports whether s closes a literal that is added to something.
func concatenates(s string) bool {
	return s != "" && strings.IndexByte("\"'`", s[0]) >= 0 && strings.HasPrefix(strings.TrimLeft(s[1:], " \t"), "+")
}

// networkRange reports whether after, the text following the address host,
// makes it a network in CIDR form: a prefix length of /24 or shorter with all
// host bits zero. A host address with a "/N" suffix is not one.
func networkRange(host, after string) bool {
	m := prefixLenRE.FindStringSubmatch(after)
	if m == nil {
		return false
	}
	p, err := netip.ParsePrefix(host + "/" + m[1])
	return err == nil && p.Bits() <= 24 && p.Masked() == p
}

// prefixLenRE is "/N" with nothing that would make it part of a URL path.
var prefixLenRE = regexp.MustCompile(`^/(\d{1,2})(?:$|\.(?:$|\D)|[^\w./])`)
