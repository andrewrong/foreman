package privguard

import (
	"regexp"
	"strings"
)

// A content checksum is public by nature: it is the value of a manifest key
// whose name says so (sha256, sha1), and its length is the one the algorithm produces. The
// long-hex rule skips exactly that shape (D-160); the same hex under any other
// key, with another length, or in prose is still reported.

// checksumKeyRe finds the key a value belongs to: key, then ':' or '=', then
// an optional quote, at the end of the text before the value. Group 1 is what
// precedes the key, group 2 the key.
var checksumKeyRe = regexp.MustCompile(`(?i)(^|.*?[\s{\[,-])["']?([a-z][a-z0-9_.-]*)["']?\s*[:=]\s*["']?$`)

// checksumTailRe is what may follow the value: a closing quote, JSON/YAML
// punctuation and a trailing comment, or the next key of the same object
// line; nothing else.
var checksumTailRe = regexp.MustCompile(
	`^["']?\s*(?:[,}\]]\s*)*(?:(?:#|//).*)?$|^["']?\s*,\s*["']?[A-Za-z_][\w.-]*["']?\s*[:=]`)

// checksumLengths maps a key suffix to the one hex length it may have. Only
// the two algorithms whose names say what the value is are listed: a generic
// key (hash, digest, checksum) or md5 / 32 hex says nothing about the value,
// and many real API keys are 32 hex.
func checksumLengths() map[string]int {
	return map[string]int{"sha256": 64, "sha1": 40}
}

// notChecksumValue is the long-hex filter: it drops a match that is the whole
// value of a checksum-named key in `"key": "value"`, `key: value` or
// `key = "value"` form with the length of the algorithm.
func notChecksumValue(line string, s, e int) bool {
	m := checksumKeyRe.FindStringSubmatch(line[:s])
	if m == nil || !checksumTailRe.MatchString(line[e:]) {
		return true
	}
	if pre := strings.TrimSpace(m[1]); pre != "" && !strings.ContainsAny(pre[len(pre)-1:], "{[,-") {
		return true // the key follows prose: "the hash: <hex>"
	}
	key := strings.ToLower(m[2])
	for suffix, n := range checksumLengths() {
		if strings.HasSuffix(key, suffix) && e-s == n {
			return false
		}
	}
	return true
}

func keepLongHex(line string, s, e int) bool {
	return notRepeated(line, s, e) && notChecksumValue(line, s, e)
}
