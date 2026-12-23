package privguard

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The patterns below describe forbidden shapes. They are assembled from
// pieces so that this file does not itself contain what it looks for.

func join(parts ...string) string { return strings.Join(parts, "") }

func builtinRules() []rule {
	pathPrefixes := join(`/Us`, `ers/|/ho`, `me/|/Vol`, `umes/|/priv`, `ate/tmp`)
	winPath := join(`[A-Za-z]:\\Us`, `ers\\`)
	// A prefix only counts at the start of a token, so URLs like
	// https://host/x/home/y are not paths.
	pathRe := `(?:^|[^\w.~-])((?:` + pathPrefixes + `|` + winPath + `)[^\s"'` + "`" + `<>)\]]*)`
	ipv4 := `(?:\d{1,3}\.){3}\d{1,3}`
	pemBegin := join(`-----BEG`, `IN [A-Z ]*PRIV`, `ATE KEY-----`)

	return []rule{
		// P1: known credential formats are the gitleaks rules (gitleaks.go,
		// D-287); here only the shapes they do not cover on one line. The
		// inline marker never exempts these.
		{rule: RuleSecrets, kind: "private-key", secret: true, re: regexp.MustCompile(pemBegin), pre: contains(`-----BEG`)},
		{rule: RuleSecrets, kind: "url-credentials", secret: true, re: regexp.MustCompile(
			`://[^/\s:@]+:([^/\s@]+)@`), pre: contains(`://`)},

		// P2: local identity.
		{rule: RuleIdentity, kind: "abs-path", re: regexp.MustCompile(pathRe),
			pre: containsAny(join(`/Us`, `ers/`), join(`/ho`, `me/`), join(`/Vol`, `umes/`), join(`/priv`, `ate/tmp`), join(`:\Us`, `ers\`))},
		{rule: RuleIdentity, kind: "email", re: regexp.MustCompile(
			`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`), pre: contains(`@`), keep: notPlaceholderEmail},
		{rule: RuleIdentity, kind: "ipv4", re: regexp.MustCompile(
			`(?:^|[^\w.])(` + ipv4 + `(?::\d{1,5})?)(?:$|[^\w])`), pre: hasDigitDotDigit, keep: validIPv4},
		{rule: RuleIdentity, kind: "host-port", re: regexp.MustCompile(
			`(?:^|[^\w.-])((?:localhost|[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}):\d{2,5})\b`),
			pre: hasColonDigits, keep: notFileLine},
		{rule: RuleIdentity, kind: "chat-id", re: regexp.MustCompile(`(?:^|[^\w])(-100\d{9,})\b`), pre: contains(`-100`)},
	}
}

// The prefilters are cheap necessary conditions for a rule's regexp: when one
// rejects a text, the regexp cannot match it. Go's regexp has no literal-prefix
// shortcut for these patterns, so skipping the NFA on texts and lines that lack
// the shape is most of the scan time.
func contains(lit string) func(string) bool {
	return func(s string) bool { return strings.Contains(s, lit) }
}

func containsAny(lits ...string) func(string) bool {
	return func(s string) bool {
		for _, l := range lits {
			if strings.Contains(s, l) {
				return true
			}
		}
		return false
	}
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// hasDigitDotDigit: an IPv4 address holds a digit, a dot and a digit.
func hasDigitDotDigit(s string) bool {
	for i := 1; i+1 < len(s); i++ {
		if s[i] == '.' && isDigit(s[i-1]) && isDigit(s[i+1]) {
			return true
		}
	}
	return false
}

// hasColonDigits: host:port needs a colon and at least two port digits.
func hasColonDigits(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == ':' && isDigit(s[i+1]) && isDigit(s[i+2]) {
			return true
		}
	}
	return false
}

// notNoreply keeps an email match that is not a noreply address: a noreply
// local part, or a domain with a "noreply" label (users.noreply.github.com).
func notNoreply(line string, s, e int) bool {
	addr := strings.ToLower(line[s:e])
	at := strings.LastIndexByte(addr, '@')
	local, domain := addr[:at], addr[at+1:]
	if local == "noreply" || local == "no-reply" || local == "donotreply" {
		return false
	}
	return !slices.Contains(strings.Split(domain, "."), "noreply")
}

// notPlaceholderEmail is the P2 email filter: noreply addresses and addresses
// in the domains RFC 2606 reserves for examples cannot identify anyone.
func notPlaceholderEmail(line string, s, e int) bool {
	if !notNoreply(line, s, e) {
		return false
	}
	domain := strings.ToLower(line[s:e])
	domain = domain[strings.LastIndexByte(domain, '@')+1:]
	for _, d := range []string{"example.com", "example.net", "example.org"} {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			return false
		}
	}
	for _, tld := range []string{".invalid", ".example", ".test", ".localhost"} {
		if strings.HasSuffix(domain, tld) {
			return false
		}
	}
	return true
}

// validIPv4 keeps well-formed addresses; loopback (127.0.0.0/8), the
// unspecified address 0.0.0.0 and the RFC 5737 documentation ranges name no
// real host and are dropped.
func validIPv4(line string, s, e int) bool {
	if e+1 < len(line) && line[e] == '.' && line[e+1] >= '0' && line[e+1] <= '9' {
		return false // part of a longer dotted number, e.g. a version
	}
	host, _, _ := strings.Cut(line[s:e], ":")
	octets := strings.Split(host, ".")
	for _, o := range octets {
		n, err := strconv.Atoi(o)
		if err != nil || n > 255 || (len(o) > 1 && o[0] == '0') {
			return false
		}
	}
	switch {
	case octets[0] == "127", host == "0.0.0.0":
		return false
	case strings.HasPrefix(host, "192.0.2."), strings.HasPrefix(host, "198.51.100."), strings.HasPrefix(host, "203.0.113."):
		return false
	}
	return true
}

// fileExts are source and config extensions whose "name.ext:NN" form is a
// file:line reference. Where an extension is also a real ccTLD (.md, .sh,
// .py, .rs, .cs, .pl), the file reference wins: docs cite such files far more
// often than they name hosts under those TLDs (D-483).
func fileExts() map[string]bool {
	return map[string]bool{
		"go": true, "mod": true, "sum": true, "md": true, "txt": true, "sql": true, "sh": true, "bash": true, "zsh": true,
		"yaml": true, "yml": true, "json": true, "jsonl": true, "toml": true, "proto": true,
		"html": true, "css": true, "scss": true, "sass": true, "less": true,
		"js": true, "mjs": true, "cjs": true, "jsx": true, "ts": true, "tsx": true, "mts": true, "cts": true,
		"vue": true, "svelte": true,
		"py": true, "rb": true, "rs": true, "kt": true, "kts": true, "swift": true, "java": true, "scala": true,
		"c": true, "h": true, "cc": true, "cpp": true, "hpp": true, "cs": true, "php": true, "pl": true,
		"lua": true, "dart": true, "ex": true, "exs": true,
	}
}

// notFileLine rejects "name.go:12" style file:line references.
func notFileLine(line string, s, e int) bool {
	host, _, _ := strings.Cut(line[s:e], ":")
	i := strings.LastIndexByte(host, '.')
	return i < 0 || !fileExts()[strings.ToLower(host[i+1:])]
}
