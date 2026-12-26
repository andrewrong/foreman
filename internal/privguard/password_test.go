package privguard

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const pwKind = "password-literal"

// pwValue is a password-shaped value, assembled so that no tracked line holds
// an assignment of it.
func pwValue() string { return j("Summer", "2026!") }

// assign is name+op+value with the given quote.
func assign(name, op, quote, value string) string { return name + op + quote + value + quote }

func hardcodedLines() []string {
	v := pwValue()
	long := strings.Repeat("aB3!", 200)
	return []string{
		assign("password", " = ", `"`, v),
		assign("PassWord", "=", `'`, v),
		assign("passwd", " := ", "`", v),
		assign("pwd", " = ", `"`, v),
		assign("PWD_ADMIN", "=", `"`, v),
		assign("dbPwd", " := ", `"`, v),
		assign("db_pwd", ": ", `'`, v),
		assign("dbPassword", " := ", `"`, v),
		assign("DB_PASSWORD", "=", `"`, v),
		assign("db-password", ": ", `"`, v),
		assign(`"password"`, ": ", `"`, v),
		assign(`'password'`, " => ", `'`, v),
		assign(`config["password"]`, " = ", `"`, v),
		assign("password", ": string = ", `'`, v),
		assign("var password string", " = ", `"`, v),
		assign("password", ": str = ", `'`, v),
		assign("password", " = ", `"`, long),
		assign("password", " = ", `"`, j("abcd", "efgh")),
		assign("password", " = ", `"`, j("P@$$w0rd", "#1")),
		assign("password", " = ", `"`, j("x9${SUFFIX}", "Qq7")),
		assign("password", " = ", `"`, j(`esc\"`, "aped99")),
		`{"user":"a","password":"` + v + `"}`,
	}
}

func referenceLines() []string {
	s := []string{
		assign("password", " = ", `"`, "${DB_PASSWORD}"),
		assign("password", " = ", `"`, "$DB_PASSWORD"),
		assign("password", " = ", `"`, "$(cat secret.txt)"),
		assign("password", ": ", `"`, "{{ .Values.password }}"),
		assign("password", " = ", `"`, "${var.db_user}-${var.db_pass}"),
		assign("password", " = ", `"`, "%s%s%s%s%s"),
		assign("password", " = ", `"`, "<your-password>"),
		assign("password", " = f", `"`, "{self.password}"),
		assign("password", " = ", `"`, ""),
		assign("password", " = ", `"`, "short12"),
		assign("password", " = ", `"`, "changeme"),
		assign("password", " = ", `"`, "CHANGE_ME"),
		assign("password", " = ", `"`, "********"),
		assign("password", " = ", `"`, "xxxxxxxx"),
		assign("password", " = ", `"`, "your_password"),
		assign("password", " = ", `"`, "[redacted:password-literal]"),
		assign("passwordError", " = ", `"`, "Password must be at least 8 characters"),
		assign(`"password"`, ": ", `"`, "请输入至少八位的密码"),
		"Password string `json:\"password\" validate:\"required,min=8\"`",
		"Passwd string `yaml:\"passwd,omitempty\" env:\"APP_PASSWD\"`",
		"password: string;",
		"  password: String!",
		"func login(user, password string) error {",
		"password := os.Getenv(\"DB_PASSWORD\")",
		"const password = process.env.DB_PASSWORD",
		assign("cwd", " = ", `"`, "workspace-dir"),
		assign("OLDPWD", "=", `"`, "workspace-dir"),
		assign("cwdPwdless", " = ", `"`, "workspace-dir"),
		assign("pwd", " := ", `"`, "/var/lib/app"),
		assign("pwd", " = ", `"`, "./testdata/x"),
		"PWD=\"$(pwd)\"",
		"cd \"$PWD\" && ls",
		"pwd, err := os.Getwd()",
		`<input type="password" autocomplete="current-password">`,
	}
	return s
}

// D-635: a password written into code is refused at the push gate, whatever
// the file's name, and the report never carries the value.
func TestPushGateRefusesPasswordLiteral(t *testing.T) {
	lines := hardcodedLines()
	for _, name := range []string{"a.go", "a_test.go", "docs/a.md", "infra/prod.tfvars", "infra/main.tf.tmpl", "infra/main.tf"} {
		r := newGateRepo(t, map[string]string{name: "x\n"})
		r.commit("add", noreplyAddr, map[string]string{name: strings.Join(lines, "\n") + "\n"})
		ref := refusal(t, r.check(""))
		got := describe(ref)
		for i, l := range lines {
			at := fmt.Sprintf(":%d: ", i+1)
			if !strings.Contains(got, at) {
				t.Errorf("%s: line %q not refused", name, l)
			}
		}
		if !strings.Contains(got, pwKind) || !strings.Contains(ref.Report("push"), pwKind+" [P1] matches ") {
			t.Errorf("%s: the rule is not named: %s", name, ref.Report("push"))
		}
		if strings.Contains(got+ref.Report("push")+ref.Error(), pwValue()) {
			t.Errorf("%s: the value is in the report", name)
		}
	}
}

func TestPushGatePassesPasswordReferences(t *testing.T) {
	for _, l := range referenceLines() {
		if got := mustScanner(t, Config{}).Scan("a.go", []byte(l)); has(got, pwKind) {
			t.Errorf("%q refused", l)
		}
	}
	r := newGateRepo(t, map[string]string{"a.go": "x\n"})
	r.commit("add", noreplyAddr, map[string]string{"a.go": strings.Join(referenceLines(), "\n") + "\n"})
	if err := r.check(""); err != nil {
		t.Fatalf("references refused: %v", err)
	}
}

func TestPushGatePasswordLiteralAllowMarker(t *testing.T) {
	line := assign("password", " = ", `"`, pwValue())
	r := newGateRepo(t, map[string]string{".privguard/allow.yaml": "reasons:\n  - id: fixture\n    why: a test value\n", "a.go": "x\n"})
	r.commit("marked", noreplyAddr, map[string]string{"a.go": line + " // gitleaks:allow\n" + line + " // " + j("privguard:", "allow fixture") + "\n"})
	if err := r.check(""); err != nil {
		t.Fatalf("marked test values refused: %v", err)
	}
	r.commit("bad", noreplyAddr, map[string]string{"a.go": line + " // " + j("privguard:", "allow unknown") + "\n"})
	if got := describe(refusal(t, r.check(""))); !strings.Contains(got, pwKind) {
		t.Fatalf("unregistered reason: %s", got)
	}
	// The registered reason still exempts no token on the same line.
	r = newGateRepo(t, map[string]string{".privguard/allow.yaml": "reasons:\n  - id: fixture\n    why: a test value\n", "a.go": "x\n"})
	r.commit("tok", noreplyAddr, map[string]string{"a.go": assign("password", " = ", `"`, fakeCreds()["github-pat"]) + " // " + j("privguard:", "allow fixture") + "\n"})
	if got := describe(refusal(t, r.check(""))); !strings.Contains(got, "github-pat") {
		t.Fatalf("token exempted: %s", got)
	}
}

// A marker exempts the rules that honour it, not what overlaps them.
func TestPrivguardPasswordMarkerExemptsNoOverlap(t *testing.T) {
	sc := mustScanner(t, Config{OwnSecrets: []string{pwValue()}, AllowReasons: []string{"fixture"}})
	marks := []string{" // gitleaks:allow", " // " + j("privguard:", "allow fixture")}
	for _, mark := range marks {
		if got := sc.Scan("a.go", []byte(assign("password", " = ", `"`, pwValue())+mark)); !has(got, "own-secret") {
			t.Errorf("own secret%s: %v", mark, got)
		}
	}
	addr := email()
	if got := sc.Scan("a.go", []byte(assign("password", " = ", `"`, addr)+marks[0])); !has(got, "email") || has(got, pwKind) {
		t.Errorf("address under gitleaks marker: %v", got)
	}
}

func TestScanTreeRefusesPasswordLiteral(t *testing.T) {
	r := newGateRepo(t, map[string]string{"prod.tfvars": assign("db_password", " = ", `"`, pwValue()) + "\n"})
	hits, err := ScanTreeHits(context.Background(), r.dir, "HEAD", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].File != "prod.tfvars" || hits[0].Kind != pwKind {
		t.Fatalf("hits = %v", hits)
	}
}

// Redaction masks the value only, also for owner text (secrets only); the
// generic random-string rule stays advisory.
func TestPrivguardRedactCoversPasswordLiteral(t *testing.T) {
	line := assign("password", " = ", `"`, pwValue())
	want := assign("password", " = ", `"`, "[redacted:"+pwKind+"]")
	for _, sc := range []*Scanner{mustScanner(t, Config{}), mustScanner(t, Config{SecretsOnly: true})} {
		if got := sc.Redact(line); got != want {
			t.Errorf("redacted = %q", got)
		}
		if got := sc.ScanText("title", want); len(got) != 0 {
			t.Errorf("redacted text flagged again: %v", got)
		}
	}
	generic := assign("api_key", " = ", `"`, j("xK9mP2vQ7rT4wY8z", "A3bC6dE1fG5hJ0nL"))
	sc := mustScanner(t, Config{})
	if got := sc.Scan("a.go", []byte(generic)); len(got) != 0 {
		t.Errorf("generic secret blocks: %v", got)
	}
	if got := sc.Advise("a.go", generic); len(got) != 1 {
		t.Errorf("generic secret not advised: %v", got)
	}
}
