package privguard

import (
	_ "embed" // the vendored default rule set
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

// The known-format secret rules are the default rule set of gitleaks v8
// (MIT), vendored as gitleaks.toml and read with a light loader instead of
// importing the module, whose dependency tree is far larger than the part
// used here (D-287, D-077). Every rule except generic-api-key blocks; that
// one only advises (Scanner.Advise).

//go:embed gitleaks.toml
var gitleaksTOML string

// genericKind is the kind of an advisory finding.
const genericKind = "generic-secret"

type tomlAllow struct {
	Paths       []string
	Regexes     []string
	Stopwords   []string
	RegexTarget string
	Condition   string
}

type tomlRule struct {
	ID          string
	Regex       string
	Path        string
	Keywords    []string
	Entropy     float64
	SecretGroup int
	Allowlists  []tomlAllow
}

type tomlFile struct {
	Allowlist tomlAllow
	Rules     []tomlRule
}

// allow is a compiled allowlist.
type allow struct {
	paths, regexes []*regexp.Regexp
	stops          []string
	target         string // secret (default), match or line
	and            bool
}

func compileAllow(a tomlAllow) allow {
	out := allow{stops: lowerAll(a.Stopwords), target: a.RegexTarget, and: strings.EqualFold(a.Condition, "AND")}
	for _, p := range a.Paths {
		if re, err := regexp.Compile(p); err == nil {
			out.paths = append(out.paths, re)
		}
	}
	for _, p := range a.Regexes {
		if re, err := regexp.Compile(p); err == nil {
			out.regexes = append(out.regexes, re)
		}
	}
	return out
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}

func anyMatch(res []*regexp.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// excuses reports whether the allowlist clears a finding in file name, whose
// secret is secret, whole match match, on line.
func (a allow) excuses(name, secret, match, line string) bool {
	var crit []bool
	if len(a.paths) > 0 && name != "" {
		crit = append(crit, anyMatch(a.paths, name))
	} else if len(a.paths) > 0 {
		crit = append(crit, false)
	}
	if len(a.regexes) > 0 {
		target := secret
		switch a.target {
		case "match":
			target = match
		case "line":
			target = line
		}
		crit = append(crit, anyMatch(a.regexes, target))
	}
	if len(a.stops) > 0 {
		low, hit := strings.ToLower(secret), false
		for _, w := range a.stops {
			if strings.Contains(low, w) {
				hit = true
				break
			}
		}
		crit = append(crit, hit)
	}
	if len(crit) == 0 {
		return false
	}
	for _, c := range crit {
		if c && !a.and {
			return true
		}
		if !c && a.and {
			return false
		}
	}
	return a.and
}

// glRule is one rule; its expressions compile on first use, so a text that
// holds none of a rule's keywords never pays for it.
type glRule struct {
	raw   tomlRule
	id    string
	low   []string
	once  sync.Once
	re    *regexp.Regexp
	path  *regexp.Regexp
	allow []allow
	err   error
}

func (r *glRule) compile() error {
	r.once.Do(func() {
		if r.re, r.err = regexp.Compile(r.raw.Regex); r.err != nil {
			r.err = fmt.Errorf("privguard: rule %s: %w", r.id, r.err)
			return
		}
		if r.raw.Path != "" {
			if r.path, r.err = regexp.Compile(r.raw.Path); r.err != nil {
				r.err = fmt.Errorf("privguard: rule %s path: %w", r.id, r.err)
				return
			}
		}
		for _, a := range r.raw.Allowlists {
			r.allow = append(r.allow, compileAllow(a))
		}
	})
	return r.err
}

// hasKeyword is gitleaks' cheap prefilter: low is the lower-cased text.
func (r *glRule) hasKeyword(low string) bool {
	if r.raw.Regex == "" {
		return false // path-only rule: an empty regexp never yields a hit
	}
	if len(r.low) == 0 {
		return true
	}
	for _, k := range r.low {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

// glSet is the parsed rule set.
type glSet struct {
	blocking []*glRule
	generic  *glRule
	global   allow
}

func loadGitleaks() (*glSet, error) {
	var f tomlFile
	if _, err := toml.Decode(gitleaksTOML, &f); err != nil {
		return nil, fmt.Errorf("privguard: embedded rules: %w", err)
	}
	set := &glSet{global: compileAllow(f.Allowlist)}
	for _, tr := range f.Rules {
		r := &glRule{raw: tr, id: tr.ID, low: lowerAll(tr.Keywords)}
		if tr.ID == "generic-api-key" {
			set.generic = r
		} else {
			set.blocking = append(set.blocking, r)
		}
	}
	if set.generic == nil {
		return nil, fmt.Errorf("privguard: embedded rules have no generic-api-key")
	}
	return set, nil
}

// compileAll compiles every rule, for the test that guards a rule-set update.
func (g *glSet) compileAll() error {
	for _, r := range append([]*glRule{g.generic}, g.blocking...) {
		if err := r.compile(); err != nil {
			return err
		}
	}
	return nil
}

// withKeywordsIn is the set restricted to the blocking rules that can match
// somewhere in text.
func (g *glSet) withKeywordsIn(text string) *glSet {
	low := strings.ToLower(text)
	cp := &glSet{global: g.global, generic: g.generic}
	for _, r := range g.blocking {
		if r.hasKeyword(low) {
			cp.blocking = append(cp.blocking, r)
		}
	}
	return cp
}

// scan applies one rule to line (file name may be empty: Redact and the
// line redactors have none).
func (g *glSet) scan(r *glRule, name, line string) []hit {
	if r.compile() != nil || (r.path != nil && name != "" && !r.path.MatchString(name)) {
		return nil
	}
	var out []hit
	for _, m := range r.re.FindAllStringSubmatchIndex(line, -1) {
		s, e := r.secretSpan(m)
		if s < 0 || e <= s {
			continue
		}
		secret, match := line[s:e], line[m[0]:m[1]]
		if r.raw.Entropy != 0 && shannon(secret) <= r.raw.Entropy {
			continue
		}
		if g.global.excuses(name, secret, match, line) || g.global.excusedPath(name) || r.excused(name, secret, match, line) {
			continue
		}
		out = append(out, hit{rule: RuleSecrets, kind: r.id, secret: true, s: s, e: e})
	}
	return out
}

// secretSpan is the span of the secret in one match: the rule's secret group,
// else the first non-empty capture group, else the whole match.
func (r *glRule) secretSpan(m []int) (int, int) {
	if r.raw.SecretGroup > 0 && 2*r.raw.SecretGroup+1 < len(m) {
		return m[2*r.raw.SecretGroup], m[2*r.raw.SecretGroup+1]
	}
	for i := 2; i+1 < len(m); i += 2 {
		if m[i] >= 0 && m[i+1] > m[i] {
			return m[i], m[i+1]
		}
	}
	return m[0], m[1]
}

// excused reports whether one of the rule's own allowlists clears the hit.
func (r *glRule) excused(name, secret, match, line string) bool {
	for _, a := range r.allow {
		if a.excuses(name, secret, match, line) {
			return true
		}
	}
	return false
}

// excusedPath reports whether the file is in the global path allowlist.
func (a allow) excusedPath(name string) bool { return name != "" && anyMatch(a.paths, name) }

// blockingHits are the known-format hits in line.
func (g *glSet) blockingHits(name, line string) []hit {
	low := strings.ToLower(line)
	var out []hit
	for _, r := range g.blocking {
		if r.hasKeyword(low) {
			out = append(out, g.scan(r, name, line)...)
		}
	}
	return out
}

// shannon is the Shannon entropy of s over its bytes, in bits per byte.
func shannon(s string) float64 {
	if s == "" {
		return 0
	}
	var freq [256]float64
	for i := 0; i < len(s); i++ {
		freq[s[i]]++
	}
	n, h := float64(len(s)), 0.0
	for _, f := range freq {
		if f > 0 {
			p := f / n
			h -= p * math.Log2(p)
		}
	}
	return h
}
