package privguard

import "testing"

// TestPrivguardPrefilterKeepsEveryMatch: each built-in rule's cheap prefilter
// must pass every input its regexp matches, or the scan would miss findings.
// The prefilter must also reject plain prose, which is where the speedup is.
func TestPrivguardPrefilterKeepsEveryMatch(t *testing.T) {
	samples := map[string][]string{
		"private-key":     {pem()},
		"url-credentials": {j("git clone https", "://bob:hunter2", "@host.invalid/x")},
		"abs-path":        {homePath(), volPath(), winPath(), "x " + j("/priv", "ate/tmp/y"), "at " + j("/ho", "me/bob")},
		"email":           {email(), "mail " + email() + " now"},
		"ipv4":            {ip(), ip() + ":8080", "x " + ip() + " y"},
		"host-port":       {"dial " + j("db.corp.", "io:5432"), j("localhost", ":8080 up")},
		"chat-id":         {"chat " + j("-100", "1234567890")},
	}
	prose := "plain words without any special shapes, 12 items and 3 of them"
	seen := map[string]bool{}
	for _, r := range builtinRules() {
		seen[r.kind] = true
		if r.pre == nil {
			t.Errorf("%s: no prefilter", r.kind)
			continue
		}
		for _, s := range samples[r.kind] {
			if !r.re.MatchString(s) {
				t.Errorf("%s: sample %q does not match its regexp", r.kind, s)
			} else if !r.pre(s) {
				t.Errorf("%s: prefilter rejects matching input %q", r.kind, s)
			}
		}
		if r.pre(prose) {
			t.Errorf("%s: prefilter passes plain prose", r.kind)
		}
	}
	for k := range samples {
		if !seen[k] {
			t.Errorf("no built-in rule %q", k)
		}
	}
}
