package tools

import (
	"strings"
	"testing"
)

// PR-14: a request with a valid run credential is run:<id>; one without a
// credential must name itself and is window:<name>; everything else is denied
// and audited.
func TestProdCallerIdentity(t *testing.T) {
	w := newWorld(t)

	if _, err := w.do(Request{Project: "demo", Tool: "list"}); !isDenied(err, "no-caller") {
		t.Fatalf("no credential, no name: err = %v, want denied no-caller", err)
	}
	if e := w.last(); e.Result != "denied" || e.Reason != "no-caller" || e.Tool != "list" {
		t.Errorf("audit of the refused call = %+v", e)
	}
	for _, bad := range []string{"a b", "ann/../x", strings.Repeat("x", 40)} {
		if _, err := w.do(Request{Project: "demo", Tool: "list", As: bad}); !isDenied(err, "no-caller") {
			t.Errorf("name %q: err = %v, want denied", bad, err)
		}
	}
	if _, err := w.do(Request{Project: "demo", Tool: "list", Credential: "not-issued"}); !isDenied(err, "bad-credential") {
		t.Errorf("unknown credential: err = %v, want denied bad-credential", err)
	}

	if _, err := w.do(Request{Project: "demo", Tool: "list", As: "ann"}); err != nil {
		t.Fatal(err)
	}
	if e := w.last(); e.Caller != "window:ann" {
		t.Errorf("window caller = %q", e.Caller)
	}

	cred, revoke := w.b.Issue("run-17")
	if _, err := w.do(Request{Project: "demo", Tool: "list", Credential: cred}); err != nil {
		t.Fatal(err)
	}
	if e := w.last(); e.Caller != "run:run-17" {
		t.Errorf("run caller = %q", e.Caller)
	}
	// A credential beats a self-declared name: the run cannot pose as a window.
	if _, err := w.do(Request{Project: "demo", Tool: "list", Credential: cred, As: "ann"}); err != nil {
		t.Fatal(err)
	}
	if e := w.last(); e.Caller != "run:run-17" {
		t.Errorf("credential plus --as gave caller %q, want run:run-17", e.Caller)
	}
	revoke()
	if _, err := w.do(Request{Project: "demo", Tool: "list", Credential: cred}); !isDenied(err, "bad-credential") {
		t.Errorf("revoked credential: err = %v, want denied", err)
	}
	other, _ := w.b.Issue("run-18")
	if other == cred {
		t.Error("two runs got the same credential")
	}
	if _, err := w.do(Request{Project: "nope", Tool: "list", As: "ann"}); !isDenied(err, "unknown-project") {
		t.Errorf("unknown project: err = %v", err)
	}
}

// PR-6: list names services, databases with the access this caller gets, and
// http names; it shows no path, DSN location or URL.
func TestProdListNamesOnly(t *testing.T) {
	w := newWorld(t)
	w.health["web"] = "http://127.0.0.1:9/health-secret-path"
	win, err := w.do(Request{Project: "demo", Tool: "list", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	cred, _ := w.b.Issue("run-1")
	run, err := w.do(Request{Project: "demo", Tool: "list", Credential: cred})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"api", "app (sqlite, ro)", "rwdb (sqlite, rw)", "pg (postgres, rw)", "my (mysql, unsupported)", "web"} {
		if !strings.Contains(win, want) {
			t.Errorf("window list lacks %q:\n%s", want, win)
		}
	}
	for _, want := range []string{"rwdb (sqlite, ro)", "pg (postgres, ro)"} {
		if !strings.Contains(run, want) {
			t.Errorf("run list lacks %q:\n%s", want, run)
		}
	}
	if strings.Contains(run, "rwdb (sqlite, rw)") {
		t.Errorf("a pipeline session was shown rw:\n%s", run)
	}
	for _, leak := range []string{w.log, w.db, w.secdir, "svc.env", "DATABASE_URL", "health-secret-path", "mysql-locator", "127.0.0.1", "pw-SECRETVALUE"} {
		if strings.Contains(win+run, leak) {
			t.Errorf("list shows %q", leak)
		}
	}
}
