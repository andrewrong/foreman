package privguard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Rule ids follow spec/design/privguard.yaml.
const (
	RuleSecrets  = "P1"
	RuleIdentity = "P2"
	RuleFiles    = "P3"
	RuleCommit   = "P4"
)

// Finding is one problem. It never carries the matched text.
type Finding struct {
	Rule  string        // P1..P4
	Kind  string        // e.g. "abs-path", "email", "token", "binary"
	File  string        // name given to Scan
	Line  int           // 1-based; 0 when the finding is about the whole file
	Image ApprovedImage // D-636: set on an image refusal the owner can approve
}

func (f Finding) String() string {
	if f.Line == 0 {
		return fmt.Sprintf("%s: %s [%s]", f.File, f.Kind, f.Rule)
	}
	return fmt.Sprintf("%s:%d: %s [%s]", f.File, f.Line, f.Kind, f.Rule)
}

// Config holds the values a project or its owner supplies.
type Config struct {
	// Literals are owner-specific strings (user name, host names) matched
	// case-insensitively as whole words.
	Literals []string
	// ExtraPatterns are project-declared regular expressions (business
	// account shapes, chat id shapes).
	ExtraPatterns []string
	// AllowReasons are the registered reason ids a "privguard:allow <id>"
	// marker may use. Empty means no marker is honoured.
	AllowReasons []string
	// Fingerprints exempt one specific secret match: "<kind>:<sha256 hex of
	// the match>". Never a path.
	Fingerprints []string
	// Approved are the image versions the owner approved (D-636).
	Approved []ApprovedImage
	// SecretsOnly keeps only the secret rules (tokens, private keys, URL
	// credentials) and ignores Literals and ExtraPatterns: the check for text
	// that only the owner reads (Telegram, foreman status; D-132).
	SecretsOnly bool
	// OwnSecrets are values foreman itself holds (tokens, keys). Each is
	// matched exactly wherever it appears and always blocks, whatever its
	// shape (D-287). They live in memory only and are never printed. A value
	// shorter than minOwnSecret is ignored: it would match ordinary words.
	OwnSecrets []string
}

// minOwnSecret is the shortest own secret that is matched.
const minOwnSecret = 8

// ownKind is the kind of an own-secret finding.
const ownKind = "own-secret"

type rule struct {
	rule string // P1 or P2
	kind string
	re   *regexp.Regexp
	// pre is a necessary condition for re to match; nil means always.
	pre    func(string) bool
	secret bool // true: the inline marker cannot exempt it
	// keep decides on a candidate span [s,e) of line; nil keeps all.
	keep func(line string, s, e int) bool
	// mask blanks what a scan must not report, keeping offsets; redaction
	// matches the line as it is.
	mask func(line string) string
	// span reads the reported span from a submatch index of re and may reject
	// the match; nil reports group 1 (or the whole match).
	span func(line string, m []int) (s, e int, ok bool)
	// markable: a secret rule that judges by shape, so a registered
	// "privguard:allow" reason exempts its match, as the gitleaks marker does.
	markable bool
}

func (r rule) may(s string) bool { return r.pre == nil || r.pre(s) }

// Scanner is a compiled Config.
type Scanner struct {
	rules    []rule
	gl       *glSet   // known-format rules, blocking (D-287)
	own      []string // exact own secrets
	reasons  map[string]bool
	prints   map[string]bool
	approved map[ApprovedImage]bool
}

// New compiles cfg.
func New(cfg Config) (*Scanner, error) {
	gl, err := loadGitleaks()
	if err != nil {
		return nil, err
	}
	sc := &Scanner{gl: gl, reasons: map[string]bool{}, prints: map[string]bool{}, approved: map[ApprovedImage]bool{}}
	for _, o := range cfg.OwnSecrets {
		if len(o) >= minOwnSecret {
			sc.own = append(sc.own, o)
		}
	}
	for _, r := range builtinRules() {
		if r.secret || !cfg.SecretsOnly {
			sc.rules = append(sc.rules, r)
		}
	}
	if cfg.SecretsOnly {
		return sc, nil
	}
	for _, lit := range cfg.Literals {
		lit = strings.TrimSpace(lit)
		if lit == "" {
			continue
		}
		re := regexp.MustCompile(`(?i)(?:^|[^\w])(` + regexp.QuoteMeta(lit) + `)(?:$|[^\w])`)
		sc.rules = append(sc.rules, rule{rule: RuleIdentity, kind: "owner-literal", re: re})
	}
	for _, p := range cfg.ExtraPatterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("privguard: extra pattern: %w", err)
		}
		sc.rules = append(sc.rules, rule{rule: RuleIdentity, kind: "project-pattern", re: re})
	}
	for _, r := range cfg.AllowReasons {
		sc.reasons[r] = true
	}
	for _, f := range cfg.Fingerprints {
		sc.prints[f] = true
	}
	for _, a := range cfg.Approved {
		sc.approved[a] = true
	}
	return sc, nil
}

func defaultScanner() *Scanner {
	sc, err := New(Config{})
	if err != nil {
		panic(err)
	}
	return sc
}

// Scan checks one file with the default rules: the P3 file rules, then the
// P1/P2 text rules on the content. name is used in findings and for the
// file-type rule only; it never exempts content.
func Scan(name string, content []byte) []Finding { return defaultScanner().Scan(name, content) }

// Redact replaces everything the text rules match with a [redacted:kind]
// marker, using the default (owner-independent) rules.
func Redact(text string) string { return defaultScanner().Redact(text) }

// Scan is Scan with this scanner's config.
func (sc *Scanner) Scan(name string, content []byte) []Finding {
	out := sc.checkFiles(name, content, nil)
	if skipsText(strings.ToLower(path.Ext(name)), content, out) {
		return out // refused or a binary asset; not read line by line
	}
	return append(out, sc.scanText(name, name, string(content))...)
}

var allowMarker = regexp.MustCompile(`privguard:allow\s+([A-Za-z0-9_-]+)`)

// ScanText applies the P1/P2 text rules only (commit messages, PR text): text
// of no file, so a rule's path condition does not restrict it.
func (sc *Scanner) ScanText(name, text string) []Finding { return sc.scanText("", name, text) }

// scanText scans the text of the file at path ("" for none), reported as name.
func (sc *Scanner) scanText(path, name, text string) []Finding {
	sc = sc.matching(text)
	if len(sc.rules) == 0 && len(sc.gl.blocking) == 0 && len(sc.own) == 0 {
		return nil
	}
	var out []Finding
	for i, line := range strings.Split(text, "\n") {
		out = append(out, sc.scanLine(path, name, i+1, line)...)
	}
	return out
}

// matching is sc keeping only the rules that match somewhere in text. No
// pattern can match across a newline (every class excludes it, and a newline
// satisfies the start and end guards), so a rule matches some line exactly
// when it matches the whole text: one pass per rule instead of one per line,
// with the same findings.
func (sc *Scanner) matching(text string) *Scanner {
	cp := *sc
	cp.rules = nil
	for _, r := range sc.rules {
		if r.may(text) && r.re.MatchString(text) {
			cp.rules = append(cp.rules, r)
		}
	}
	cp.gl = sc.gl.withKeywordsIn(text)
	cp.own = nil
	for _, o := range sc.own {
		if strings.Contains(text, o) {
			cp.own = append(cp.own, o)
		}
	}
	return &cp
}

// scanLine applies the text rules to one line of the file at path ("" for
// none), reported as name:lineNo.
func (sc *Scanner) scanLine(path, name string, lineNo int, line string) []Finding {
	var out []Finding
	allowed, glAllowed := false, strings.Contains(line, gitleaksAllow)
	if m := allowMarker.FindStringSubmatch(line); m != nil && sc.reasons[m[1]] {
		allowed = true
	}
	hs := sc.matches(path, line, true)
	if allowed || glAllowed {
		// Either marker exempts the password rule's own match, before it
		// merges: what overlaps it is judged as without that rule.
		hs = slices.DeleteFunc(hs, func(h hit) bool { return h.markable })
	}
	for _, h := range mergeHits(hs) {
		if allowed && !h.secret {
			continue
		}
		if glAllowed && h.secret && !h.own {
			continue
		}
		if h.secret && sc.prints[h.kind+":"+Fingerprint(line[h.s:h.e])] {
			continue
		}
		out = append(out, Finding{Rule: h.rule, Kind: h.kind, File: name, Line: lineNo})
	}
	return out
}

// Redact is Redact with this scanner's config. Inline markers are ignored.
func (sc *Scanner) Redact(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		hs := sc.hits(line)
		if len(hs) == 0 {
			continue
		}
		var b strings.Builder
		pos := 0
		for _, h := range hs {
			b.WriteString(line[pos:h.s])
			b.WriteString("[redacted:" + h.kind + "]")
			pos = h.e
		}
		b.WriteString(line[pos:])
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n")
}

type hit struct {
	rule, kind string
	secret     bool
	own        bool // an own secret: no marker exempts it
	markable   bool // see rule.markable
	s, e       int
}

// hits are the matches to redact in a line of no file.
func (sc *Scanner) hits(line string) []hit { return sc.find("", line, false) }

// find returns the non-overlapping matches in line, sorted by start.
func (sc *Scanner) find(path, line string, scanning bool) []hit {
	return mergeHits(sc.matches(path, line, scanning))
}

// matches is every rule's matches in line. path is the file the line is from
// ("" for none); scanning applies the rules' scan-only masks.
func (sc *Scanner) matches(path, line string, scanning bool) []hit {
	var hs []hit
	for _, r := range sc.rules {
		hs = append(hs, r.hits(line, scanning)...)
	}
	hs = append(hs, sc.gl.blockingHits(path, line)...)
	for _, o := range sc.own {
		for from := 0; ; {
			i := strings.Index(line[from:], o)
			if i < 0 {
				break
			}
			hs = append(hs, hit{rule: RuleSecrets, kind: ownKind, secret: true, own: true, s: from + i, e: from + i + len(o)})
			from += i + len(o)
		}
	}
	return hs
}

// hits are one rule's matches in line.
func (r rule) hits(line string, scanning bool) []hit {
	if !r.may(line) {
		return nil
	}
	text := line
	if scanning && r.mask != nil {
		text = r.mask(line)
	}
	var out []hit
	for _, m := range r.re.FindAllStringSubmatchIndex(text, -1) {
		s, e, ok := r.matched(line, m)
		if ok && (r.keep == nil || r.keep(line, s, e)) {
			out = append(out, hit{rule: r.rule, kind: r.kind, secret: r.secret, markable: r.markable, s: s, e: e})
		}
	}
	return out
}

// matched is the reported span of the submatch index m of r.re.
func (r rule) matched(line string, m []int) (int, int, bool) {
	switch {
	case r.span != nil:
		return r.span(line, m)
	case len(m) >= 4 && m[2] >= 0:
		return m[2], m[3], true
	}
	return m[0], m[1], true
}

// mergeHits sorts by start and merges overlapping matches: the earlier start
// names the result, except that a specific secret names it over the password
// rule.
func mergeHits(hs []hit) []hit {
	sort.SliceStable(hs, func(i, j int) bool { return hs[i].s < hs[j].s })
	var out []hit
	for _, h := range hs {
		n := len(out)
		if n == 0 || h.s >= out[n-1].e {
			out = append(out, h)
			continue
		}
		last := &out[n-1]
		last.e = max(last.e, h.e)
		last.secret = last.secret || h.secret
		last.own = last.own || h.own
		if last.kind == passwordKind && h.secret && h.kind != passwordKind {
			last.rule, last.kind = h.rule, h.kind
		}
	}
	return out
}

// Fingerprint is the value to put in Config.Fingerprints after "<kind>:".
func Fingerprint(match string) string {
	sum := sha256.Sum256([]byte(match))
	return hex.EncodeToString(sum[:])
}

// Advise returns the advisory findings of text: a random-looking value after
// key/secret/token/password context (the gitleaks generic rule). They never
// block, are not masked and never carry the value; the caller records them
// (D-287). Lines that already hold a blocking hit are not repeated here.
// name is the path of the file text is from.
func (sc *Scanner) Advise(name, text string) []Finding {
	if !sc.gl.generic.hasKeyword(strings.ToLower(text)) {
		return nil
	}
	var out []Finding
	for i, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, gitleaksAllow) && len(sc.gl.scan(sc.gl.generic, "", line)) > 0 && len(sc.find(name, line, true)) == 0 {
			out = append(out, Finding{Rule: RuleSecrets, Kind: genericKind, File: name, Line: i + 1})
		}
	}
	return out
}
