package privguard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Fake credentials in the documented formats, assembled at run time. None is
// a real value.
func fakeCreds() map[string]string {
	ant := "sk-an" + "t-ap" + "i03-q7Zr0Xk2Lm9Pv4Tj8Nb3Wc6Hd1Ye5Fa7Gs2Uo9Ri4Kt" + "xK9mP2vQ7rT4wY8zA3bC6dE1fG5hJ0nL2sU9tV4wX7y" + "ZdQ4mN7" + "AA"
	return map[string]string{
		"github-pat":        j("ghp_", "R7kQ2mX9vL4tP8wZ", "3bN6cD1fG5hJ0sA2", "yU9a"),
		"anthropic-api-key": ant,
		"aws-access-token":  j("AKIA", "ZQMXKPRT", "VWBN2345"),
		"slack-bot-token":   j("xox", "b-", "1234567890123-", "1234567890123-", "aB3dE5gH7jK9mN1pQ3sT5vW7"),
		"jwt": j("eyJhbGciOiJIUzI1", "NiIsInR5cCI6IkpX", "VCJ9", ".", "eyJzdWIiOiIxMjM0", "NTY3ODkwIiwibmFt", "ZSI6IkpvaG4ifQ", ".",
			"SflKxwRJSMeKKF2Q", "T4fwpMeJf36POk6y", "JV"),
	}
}

// D-287: known credential formats (the gitleaks default rules) are blocking
// P1 findings in a file and are masked in ask/notify text; the kind is the
// rule id and the redacted text no longer holds the value.
func TestPrivguardKnownFormatsBlockedAndRedacted(t *testing.T) {
	for kind, secret := range fakeCreds() {
		line := "value " + secret + "\n"
		got := Scan("notes.md", []byte(line))
		if !has(got, kind) {
			t.Errorf("%s: not flagged: %v", kind, kinds(got))
		}
		for _, f := range got {
			if f.Kind == kind && f.Rule != RuleSecrets {
				t.Errorf("%s: rule %s, want %s", kind, f.Rule, RuleSecrets)
			}
		}
		out := Redact(line)
		if strings.Contains(out, secret) || !strings.Contains(out, "[redacted:"+kind+"]") {
			t.Errorf("%s: redact left %q", kind, out)
		}
		// the inline marker never exempts a secret
		marked := Config{AllowReasons: []string{"why"}}
		sc, err := New(marked)
		if err != nil {
			t.Fatal(err)
		}
		if got := sc.ScanText("notes.md", line+"# privguard:allow why"); len(got) == 0 {
			t.Errorf("%s: exempted by an allow marker", kind)
		}
	}
}

// D-287: what is not a credential is neither flagged nor masked. Long
// identifiers and hashes carried the old shape rules' false positives.
func TestPrivguardNotSecretsLeftAlone(t *testing.T) {
	for _, s := range []string{
		"TestForceBackfillCoversIndexRv20FromNov27",
		"func TestForceBackfillIndexRv20Rv60Rv120FromNov27(t *testing.T) {",
		"digest " + strings.Repeat("9f3a", 10),
		"commit " + j("0123456789abcdef", "0123456789abcdef", "01234567"),
		"random " + j("xK9mP2vQ7rT4wY8z", "A3bC6dE1fG5hJ0nL", "2sU9tV4wX7yZ"),
		"blob " + j("Zm9vYmFyQmF6UXV4", "MTIzNDU2Nzg5MEFi", "Q2RFZkdIaUprTG1O"),
	} {
		if got := Scan("x.md", []byte(s)); len(got) != 0 {
			t.Errorf("%q flagged: %v", s, kinds(got))
		}
		if out := Redact(s); out != s {
			t.Errorf("%q redacted to %q", s, out)
		}
		if got := mustScanner(t, Config{}).Advise("x.md", s); len(got) != 0 {
			t.Errorf("%q advised: %v", s, got)
		}
	}
}

func mustScanner(t *testing.T, cfg Config) *Scanner {
	t.Helper()
	sc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// D-287: a value foreman itself holds is matched exactly wherever it appears,
// always blocks, and is masked, whatever its shape. It reaches the scanner
// through Config, never through a package-level registry (MD-13).
func TestPrivguardOwnSecretExactMatch(t *testing.T) {
	own := j("plain-", "fake-own-", "secret-value-1")
	sc := mustScanner(t, Config{OwnSecrets: []string{own, "short"}})
	text := "line one\nthe value " + own + " in the middle\nword short stays\n"
	got := sc.ScanText("diff.txt", text)
	if len(got) != 1 || got[0].Kind != "own-secret" || got[0].Rule != RuleSecrets || got[0].Line != 2 {
		t.Fatalf("findings: %+v", got)
	}
	if out := sc.Redact(text); strings.Contains(out, own) || !strings.Contains(out, "[redacted:own-secret]") || !strings.Contains(out, "word short stays") {
		t.Errorf("redact: %q", out)
	}
	if strings.Contains(got[0].String(), own) {
		t.Error("finding prints the value")
	}
	// the owner-text and terms checkers take them too
	for name, c := range map[string]Checker{"secrets": SecretsChecker{OwnSecrets: []string{own}}, "terms": TermsChecker{OwnSecrets: []string{own}}} {
		out, n, err := CheckText(c, "echo "+own)
		if err != nil || n != 1 || strings.Contains(out.String(), own) {
			t.Errorf("%s checker: %q %d %v", name, out, n, err)
		}
	}
}

// D-287: through the commit gate on a real repository: a diff that adds a
// configured own secret is refused with a finding that names file and line
// but not the value.
func TestPrivguardOwnSecretBlocksPush(t *testing.T) {
	own := j("opaque", "-fake-", "credential", "-4821")
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("work", noreplyAddr, map[string]string{"a.txt": "keep\nexport X=" + own + "\n"})
	err := PushGate{TermsPath: filepath.Join(t.TempDir(), "absent.txt"), OwnSecrets: []string{own}}.Check(context.Background(), r.dir, "base", "HEAD")
	ref := refusal(t, err)
	d := describe(ref)
	if !strings.Contains(d, "a.txt@") || !strings.Contains(d, ":2: own-secret [P1]") || strings.Contains(d, own) || strings.Contains(ref.Report("push"), own) {
		t.Errorf("findings: %s", d)
	}
}

// D-287: a random-looking value after key/secret/token/password context is
// advisory: it is reported, never blocks, is not redacted. Without context a
// random string yields nothing at all.
func TestPrivguardGenericKeyAdvisoryOnly(t *testing.T) {
	random := j("xK9mP2vQ7rT4wY8z", "A3bC6dE1fG5hJ0nL", "2sU9tV4wX7yZ")
	line := `api_key = "` + random + `"`
	if got := Scan("cfg.yaml", []byte(line)); len(got) != 0 {
		t.Errorf("advisory value blocks: %v", kinds(got))
	}
	if out := Redact(line); out != line {
		t.Errorf("advisory value redacted: %q", out)
	}
	adv := mustScanner(t, Config{}).Advise("cfg.yaml", "ok\n"+line+"\n")
	if len(adv) != 1 || adv[0].Kind != "generic-secret" || adv[0].Line != 2 || adv[0].File != "cfg.yaml" || strings.Contains(adv[0].String(), random) {
		t.Fatalf("advice: %+v", adv)
	}
	for _, none := range []string{random, "see " + random + " here", `name = "ForceBackfillCoversIndexRv20FromNov27Today"`, `token = "changeme"`} {
		if got := mustScanner(t, Config{}).Advise("cfg.yaml", none); len(got) != 0 {
			t.Errorf("%q advised: %v", none, got)
		}
	}

	// the push gate passes and hands the advice to Warn, without the value
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("work", noreplyAddr, map[string]string{"cfg.yaml": line + "\n"})
	var warned []string
	g := PushGate{TermsPath: filepath.Join(t.TempDir(), "absent.txt"), Warn: func(s string) { warned = append(warned, s) }}
	if err := g.Check(context.Background(), r.dir, "base", "HEAD"); err != nil {
		t.Fatalf("advisory refused the push: %v", err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "cfg.yaml@") || !strings.Contains(warned[0], ":1: generic-secret") || strings.Contains(warned[0], random) {
		t.Errorf("warned: %q", warned)
	}
}

// D-287: the embedded rule set loads, and one blocking rule per family of the
// old token rule exists in it.
func TestPrivguardEmbeddedRulesLoad(t *testing.T) {
	rs, err := loadGitleaks()
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.compileAll(); err != nil {
		t.Fatal(err)
	}
	if len(rs.blocking) < 150 {
		t.Fatalf("blocking rules: %d", len(rs.blocking))
	}
	if rs.generic == nil {
		t.Fatal("no generic-api-key rule")
	}
	for _, r := range rs.blocking {
		if r.id == "generic-api-key" {
			t.Error("generic rule is blocking")
		}
	}
	if _, err := os.Stat("gitleaks.toml"); err != nil {
		t.Error(err)
	}
}
