package tools

import (
	"strings"
	"testing"
)

// PR-14: a request must name itself and is window:<name>; everything else is
// denied and audited.
func TestProdCallerIdentity(t *testing.T) {
	t.Parallel()
	w := newWorld(t)

	if _, err := w.do(Request{Project: "demo", Tool: "list"}); !isDenied(err, "no-caller") {
		t.Fatalf("no name: err = %v, want denied no-caller", err)
	}
	if e := w.last(); e.Result != "denied" || e.Reason != "no-caller" || e.Tool != "list" {
		t.Errorf("audit of the refused call = %+v", e)
	}
	for _, bad := range []string{"a b", "ann/../x", strings.Repeat("x", 40)} {
		if _, err := w.do(Request{Project: "demo", Tool: "list", As: bad}); !isDenied(err, "no-caller") {
			t.Errorf("name %q: err = %v, want denied", bad, err)
		}
	}
	if _, err := w.do(Request{Project: "demo", Tool: "list", As: "ann"}); err != nil {
		t.Fatal(err)
	}
	if e := w.last(); e.Caller != "window:ann" {
		t.Errorf("window caller = %q", e.Caller)
	}

	if _, err := w.do(Request{Project: "nope", Tool: "list", As: "ann"}); !isDenied(err, "unknown-project") {
		t.Errorf("unknown project: err = %v", err)
	}
}

// PR-6: list names services, databases with the access callers get, and
// http names; it shows no path, DSN location or URL.
func TestProdListNamesOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.health["web"] = "http://127.0.0.1:9/health-secret-path"
	win, err := w.do(Request{Project: "demo", Tool: "list", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"api", "app (sqlite, ro)", "rwdb (sqlite, rw)", "pg (postgres, rw)", "my (mysql, unsupported)", "web"} {
		if !strings.Contains(win, want) {
			t.Errorf("window list lacks %q:\n%s", want, win)
		}
	}
	for _, leak := range []string{w.log, w.db, w.secdir, "svc.env", "DATABASE_URL", "health-secret-path", "mysql-locator", "127.0.0.1", "pw-SECRETVALUE"} {
		if strings.Contains(win, leak) {
			t.Errorf("list shows %q", leak)
		}
	}
}
