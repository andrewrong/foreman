package privguard

import (
	"context"
	"strings"
	"testing"
)

// tfPasswordLine is a password-shaped assignment with an obviously fake value.
func tfPasswordLine() string { return j(`pass`, `word = "fake_value_`, `12345"`) }

func chromeAgent() string {
	return j("Mozilla/5.0 AppleWebKit/537.36 Chrome/", "138.0.", "0.0 Safari/537.36 Edg/", "138.0.", "0.0")
}

// D-634: a gitleaks rule with a path condition applies to matching files only,
// at the push gate too, where findings are named path@shortsha.
func TestPushGateAppliesGitleaksRulePath(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.ts": "x\n", "main.tf": "x\n"})
	r.commit("ts", noreplyAddr, map[string]string{"a.ts": tfPasswordLine() + "\n"})
	// The line is still refused in a .ts file, by the password rule (D-635).
	if got := describe(refusal(t, r.check(""))); strings.Contains(got, "hashicorp-tf-password") || !strings.Contains(got, pwKind) {
		t.Fatalf(".ts findings = %q", got)
	}
	// '@' and '"' in a name: the second is quoted by git in the diff header.
	for _, name := range []string{"main.tf", j("v@", "1.tf"), `q"uote.tf`} {
		r.commit("tf", noreplyAddr, map[string]string{name: tfPasswordLine() + "\n"})
		got := describe(refusal(t, r.check("")))
		if !strings.Contains(got, name+"@") || !strings.Contains(got, "hashicorp-tf-password") {
			t.Errorf("%s: findings = %q", name, got)
		}
	}
}

// Every path-limited rule of the vendored set, on a matching and another path.
func TestPrivguardGitleaksRulePaths(t *testing.T) {
	samples := map[string]struct{ line, match, other string }{
		"freemius-secret-key":    {j(`"secret`, `_key" => "sk`, `_fake0Fake1Fake2Fake3Fake4Fake"`), "inc/a.php", "inc/a.ts"},
		"hashicorp-tf-password":  {tfPasswordLine(), "infra/a.HCL", "infra/a.tf.ts"},
		"kubernetes-secret-yaml": {j(`kind: Sec`, `ret data: tok`, `en: "`, `ZmFrZS12YWx1`, `ZS1ub3QtcmVhbA=="`), "k8s/a.yml", "k8s/a.md"},
		"nuget-config-password":  {j(`<add key="ClearText`, `Password" value="Fake-Value-12345" />`), "src/NuGet.config", "src/web.config"},
	}
	set, err := loadGitleaks()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range set.blocking {
		if _, ok := samples[r.id]; r.raw.Path != "" && r.raw.Regex != "" && !ok {
			t.Errorf("path-limited rule %s has no sample", r.id)
		}
	}
	sc := mustScanner(t, Config{})
	for id, s := range samples {
		if got := sc.Scan(s.match, []byte(s.line)); !has(got, id) {
			t.Errorf("%s in %s: findings %v", id, s.match, got)
		}
		if got := sc.Scan(s.other, []byte(s.line)); has(got, id) {
			t.Errorf("%s in %s: findings %v, want none of it", id, s.other, got)
		}
		// Text without a file (commit and PR text) and redaction are as before.
		if got := sc.ScanText("title", s.line); !has(got, id) {
			t.Errorf("%s in PR text: findings %v", id, got)
		}
		if got := sc.Redact(s.line); !strings.Contains(got, "[redacted:"+id+"]") {
			t.Errorf("%s redaction = %q", id, got)
		}
	}
}

// D-634: path allowlists stay off, so no file escapes the content rules.
func TestPrivguardGitleaksPathAllowlistsStayOff(t *testing.T) {
	line := j("t = \"", "gh", "p_R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a\"")
	for _, name := range []string{"resources/js/bootstrap.js", "env/lib/config.ts", "package-lock.json", "go.mod", "vendor/modules.txt"} {
		if got := mustScanner(t, Config{}).Scan(name, []byte(line)); !has(got, "github-pat") {
			t.Errorf("%s: findings %v", name, got)
		}
	}
}

// The onboarding baseline reads file content too.
func TestScanTreeAppliesGitleaksRulePath(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.ts": tfPasswordLine() + "\n", "a.tf": tfPasswordLine() + "\n"})
	hits, err := ScanTreeHits(context.Background(), r.dir, "HEAD", nil)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, h := range hits {
		kinds[h.File] += h.Kind
	}
	if kinds["a.tf"] != "hashicorp-tf-password" || kinds["a.ts"] != pwKind {
		t.Fatalf("hits = %v", hits)
	}
}

// D-634: a browser's four-part version is not an address; real addresses are.
func TestPushGatePassesBrowserVersionNotAddresses(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.ts": "x\n"})
	r.commit("ua "+chromeAgent(), noreplyAddr, map[string]string{"a.ts": "const ua = '" + chromeAgent() + "'\n"})
	if err := r.check(""); err != nil {
		t.Fatalf("browser version refused: %v", err)
	}
	addr := ip()
	for name, line := range map[string]string{
		"url":        "http://" + addr,
		"host-path":  "host/" + addr,
		"other":      "Foo/" + addr,
		"prefixed":   "MyChrome/" + addr,
		"url-chrome": "http://Chrome/" + addr,
		"port":       "Chrome/" + addr + ":8080",
		"same-line":  "Chrome/" + j("138.0.", "0.0") + " " + addr,
		"after":      addr + " " + chromeAgent(),
	} {
		assertHit(t, "ipv4", line)
		if t.Failed() {
			t.Fatalf("%s not caught", name)
		}
	}
}

func TestPrivguardRedactStillCoversBrowserVersion(t *testing.T) {
	got := mustScanner(t, Config{}).Redact("Chrome/" + j("138.0.", "0.0") + " x")
	if got != "Chrome/[redacted:ipv4] x" {
		t.Fatalf("redacted = %q", got)
	}
}
