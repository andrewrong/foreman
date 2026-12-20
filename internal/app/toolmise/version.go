package toolmise

import (
	"regexp"
	"strconv"
	"strings"
)

// plainVersion is a stable release: two to four dot-separated numbers and
// nothing else (no v prefix, no -rc1, -beta, a1 or rc1 suffix).
var plainVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}$`)

// parseVersion reads what `mise latest` printed. Surrounding white space (the
// final newline) is dropped; any other text is not a plain stable version.
func parseVersion(s string) ([]int, bool) {
	s = strings.TrimSpace(s)
	if !plainVersion.MatchString(s) {
		return nil, false
	}
	parts := strings.Split(s, ".")
	v := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		v[i] = n
	}
	return v, true
}

// compare is -1, 0 or 1 as a is older than, equal to or newer than b; a missing
// trailing number counts as 0.
func compare(a, b []int) int {
	for i := 0; i < max(len(a), len(b)); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// SameVersion reports whether a and b are the same plain stable version, by the
// comparison the release watch uses. A word ("latest"), a ref or an empty
// string is never the same as anything.
func SameVersion(a, b string) bool {
	x, okx := parseVersion(a)
	y, oky := parseVersion(b)
	return okx && oky && compare(x, y) == 0
}

// IsPlainVersion reports whether s is a plain stable version (see SameVersion);
// "1.27" counts, "latest" does not.
func IsPlainVersion(s string) bool {
	_, ok := parseVersion(s)
	return ok
}
