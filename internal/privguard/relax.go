package privguard

import (
	"net/netip"
	"strings"
)

// Values and files that cannot identify anyone or leak anything (D-589). The
// same rules serve the per-PR gate, the first-publication scan and the
// onboarding full-tree rehearsal (D-425): they all go through Scanner and
// checkFileKnown.

// docPrefixes are the RFC 5737 (IPv4) and RFC 3849 (IPv6) documentation
// ranges. RFC 1918 and CGNAT (CGNAT 100.64/10) are deliberately absent: a real
// LAN or tailnet lives there.
func docPrefixes() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
}

// reservedHost reports whether host (no port) names nothing real: loopback,
// the unspecified address, the documentation ranges, localhost and
// *.localhost, host.docker.internal, and the names RFC 2606 and RFC 6761
// reserve (example.com/net/org and their subdomains, *.example, *.test,
// *.invalid).
func reservedHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if addr, err := netip.ParseAddr(h); err == nil {
		if addr.IsLoopback() || addr.IsUnspecified() {
			return true
		}
		for _, p := range docPrefixes() {
			if p.Contains(addr) {
				return true
			}
		}
		return false
	}
	if h == "host.docker.internal" {
		return true
	}
	labels := strings.Split(h, ".")
	switch labels[len(labels)-1] {
	case "localhost", "example", "test", "invalid":
		return true
	}
	for _, d := range []string{"example.com", "example.net", "example.org"} {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// notReservedHostPort is the host-port filter: "name:port" is dropped when the
// name is reserved.
func notReservedHostPort(line string, s, e int) bool {
	host, _, _ := strings.Cut(line[s:e], ":")
	return !reservedHost(host)
}

// keepURLCredentials judges a url-credentials candidate; [s,e) is the password
// and the host follows the "@". A reserved host or a single-label name (a
// compose service, a bare "db") is a fixture, not a credential for a real
// host. A password made of variables only is no credential, and a host that
// starts in the next string literal is read from there (D-637).
func keepURLCredentials(line string, s, e int) bool {
	if onlyVariables(line[s:e]) {
		return false
	}
	rest, joined := joinHost(strings.TrimPrefix(line[e:], "@"))
	var host string
	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return true
		}
		host = rest[:end+1]
	} else {
		end := strings.IndexAny(rest, ":/?#\"'`<>)] \t")
		if end < 0 {
			end = len(rest)
		}
		host = rest[:end]
		if joined && concatenates(rest[end:]) {
			return true // the host goes on in a variable
		}
	}
	if host == "" {
		return true
	}
	if reservedHost(host) {
		return false
	}
	return strings.Contains(host, ".") || strings.Contains(host, ":")
}

// minKeyBody is the shortest base64 body that counts as key material; real
// private keys are hundreds of characters long.
const minKeyBody = 40

// keepPrivateKey judges a PEM header match [s,e). When the same line also
// closes the block, the text between must be key material: a word or a
// placeholder ("secret") is a test fixture. A header with nothing closing it on
// the line opens a real multi-line block and always hits.
func keepPrivateKey(line string, s, e int) bool {
	rest := line[e:]
	end := strings.Index(rest, "-----END")
	if end < 0 {
		return true
	}
	body := rest[:end]
	for _, esc := range []string{`\r`, `\n`} {
		body = strings.ReplaceAll(body, esc, "")
	}
	body = strings.Join(strings.Fields(body), "")
	if len(body) < minKeyBody {
		return false
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || isDigit(c) || c == '+' || c == '/' || c == '=') {
			return false
		}
	}
	return true
}

// gitleaksAllow is the inline marker gitleaks itself honours; a line that
// carries it has no P1 hit. It never exempts P2, and never exempts a value
// foreman itself holds.
const gitleaksAllow = "gitleaks:allow"

// envTemplate reports whether base is a committed environment template
// (.env.example, .env.sample, .env.template, also with a prefix): the file is
// allowed, its content is scanned like any other.
func envTemplate(base string) bool {
	b := strings.ToLower(base)
	for _, s := range []string{".env.example", ".env.sample", ".env.template"} {
		if strings.HasSuffix(b, s) {
			return true
		}
	}
	return false
}

// assetCaps are the small assets P3 lets through, with their size caps:
// images up to MaxImageBytes, audio and fonts up to MaxMediaBytes.
func assetCaps() map[string]int {
	m := map[string]int{}
	for _, e := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".svg"} {
		m[e] = MaxImageBytes
	}
	for _, e := range []string{".mp3", ".wav", ".ogg", ".m4a", ".flac", ".woff", ".woff2", ".ttf", ".otf"} {
		m[e] = MaxMediaBytes
	}
	return m
}

// screenshotName reports whether the path names a screenshot, which is never
// an asset (it shows a screen: the owner's).
func screenshotName(name string) bool {
	n := strings.ToLower(name)
	for _, s := range []string{"screenshot", "screen-shot", "截图"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	return false
}

// binaryAsset reports whether name is an asset type that is binary by nature
// (every asset type but svg, which is markup).
func binaryAsset(ext string) bool {
	_, ok := assetCaps()[ext]
	return ok && ext != ".svg"
}

// skipsText reports whether the content of name is not read line by line: a
// file refused as binary or too large, and a binary asset.
func skipsText(ext string, content []byte, fs []Finding) bool {
	for _, f := range fs {
		if f.Kind == "binary" || f.Kind == "too-large" {
			return true
		}
	}
	return binaryAsset(ext) && isBinary(content)
}
