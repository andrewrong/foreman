package tools

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/prod/audit"
)

// PR-12: secrets are masked in every tool's output; emails and business data
// stay.
func TestProdRedactsSecretsOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.proj.Prod.LinesMax = 50
	tok := token()
	own := "own-secret-value-123"
	w.b.Own = []string{own}
	w.writeLog("2026-12-08T11:00:00Z mail bob@example.com key "+tok, "2026-12-08T11:01:00Z dsn "+dsnValue, "2026-12-08T11:02:00Z own "+own)
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{tok, "pw-SECRETVALUE", own} {
		if strings.Contains(got, v) {
			t.Errorf("log output leaks %q:\n%s", v, got)
		}
	}
	if !strings.Contains(got, "[REDACTED:") || !strings.Contains(got, "bob@example.com") {
		t.Errorf("log output = %s", got)
	}

	// sql: cells and column names.
	q := fmt.Sprintf(`SELECT '%s' AS cell, 'x' AS "%s"`, tok, tok)
	out, err := w.sql("app", q, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, tok) || !strings.Contains(out, "[REDACTED:") {
		t.Errorf("sql output = %s", out)
	}
	// error text is masked too.
	_, err = w.sql("app", fmt.Sprintf(`SELECT * FROM "%s"`, tok), Request{})
	if err == nil || strings.Contains(err.Error(), tok) {
		t.Errorf("error text = %v", err)
	}

	// http body.
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte("token " + tok + "\nfine line\n"))
	}))
	defer srv.Close()
	w.health["web"] = srv.URL
	body, err := w.do(Request{Project: "demo", Tool: "http", Target: "web", As: "ann"})
	if err != nil || strings.Contains(body, tok) || !strings.Contains(body, "fine line") {
		t.Errorf("http body = %q, %v", body, err)
	}
	if e := w.last(); e.Redactions < 1 {
		t.Errorf("audit redactions = %d", e.Redactions)
	}
}

// PR-13: one Chinese notice per call that hit a secret, without the value,
// naming the place; clean calls send nothing.
func TestProdSecretLeakNotice(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tok := token()
	w.writeLog("2026-12-08T11:00:00Z fine", "2026-12-08T11:01:00Z a "+tok, "2026-12-08T11:02:00Z b "+tok)
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"}); err != nil {
		t.Fatal(err)
	}
	ns := w.noticeList()
	if len(ns) != 1 {
		t.Fatalf("notices = %d, want 1", len(ns))
	}
	n := ns[0]
	if strings.Contains(n.text, tok) || strings.Contains(n.subject, tok) {
		t.Errorf("notice carries the value: %+v", n)
	}
	for _, want := range []string{"api", "泄漏", "共 2 处", "轮换"} {
		if !strings.Contains(n.text, want) {
			t.Errorf("notice lacks %q: %s", want, n.text)
		}
	}
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"}); err != nil {
		t.Fatal(err)
	}
	ns = w.noticeList()
	if len(ns) != 2 || ns[0].subject == ns[1].subject {
		t.Errorf("second call: notices = %+v (subjects must differ)", ns)
	}
	w.writeLog("2026-12-08T11:00:00Z clean")
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"}); err != nil {
		t.Fatal(err)
	}
	if len(w.noticeList()) != 2 {
		t.Error("a clean call sent a notice")
	}
}

// PR-15/16: one audit row per call, denied and failed ones included; sql is
// stored redacted, cut and with its digest; content is never stored.
func TestProdAuditRowPerCall(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tok := token()
	w.writeLog("2026-12-08T11:00:00Z content-marker-xyz")
	_, _ = w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"})
	_, _ = w.do(Request{Project: "demo", Tool: "log", Target: "zzz", As: "ann"})
	long := "SELECT '" + tok + "' AS c, '" + strings.Repeat("a", 3000) + "'"
	_, _ = w.sql("app", long, Request{})
	_, _ = w.sql("app", "SELECT * FROM missing_table", Request{})
	es := w.audited()
	if len(es) != 4 {
		t.Fatalf("rows = %d, want 4", len(es))
	}
	var results []string
	for _, e := range es {
		results = append(results, e.Result)
		if strings.Contains(e.ArgsDigest, "content-marker-xyz") || strings.Contains(e.ArgsDigest, tok) {
			t.Errorf("digest leaks: %s", e.ArgsDigest)
		}
		if e.Project != "demo" || e.TS.IsZero() {
			t.Errorf("entry = %+v", e)
		}
	}
	if got := strings.Join(results, ","); got != "ok,denied,ok,error" {
		t.Errorf("results = %s", got)
	}
	d := es[2].ArgsDigest
	if !strings.Contains(d, "[REDACTED:") || !strings.Contains(d, " sha256=") || len(d) > audit.MaxSQLText+80 {
		t.Errorf("sql digest = %.120s (len %d)", d, len(d))
	}
}

// PR-16: the audit tool lists the project's rows in time order, honours
// --since and masks its own output.
func TestProdAuditCli(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tok := token()
	w.writeLog("2026-12-08T11:00:00Z x")
	_, _ = w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"})
	w.clk.Advance(3 * 3600 * 1e9)
	_, _ = w.do(Request{Project: "demo", Tool: "list", As: "bob"})
	_, _ = w.sql("app", "SELECT '"+tok+"'", Request{})
	all, err := w.do(Request{Project: "demo", Tool: "audit", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, tok) {
		t.Errorf("audit output leaks the value:\n%s", all)
	}
	if i, j := strings.Index(all, "window:ann"), strings.Index(all, "window:bob"); i < 0 || j < 0 || i > j {
		t.Errorf("audit output not in time order:\n%s", all)
	}
	recent, err := w.do(Request{Project: "demo", Tool: "audit", As: "ann", Since: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, "window:ann log api") || strings.Contains(recent, "window:ann log api") {
		t.Errorf("--since did not filter:\n%s", recent)
	}
}
