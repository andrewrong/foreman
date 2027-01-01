package web

import (
	"strings"
	"testing"
)

// test:web-healthz-unknown-path (D-729): an unknown path under /healthz/ is 404,
// not the page, so a probe of a renamed route fails; the two health routes and
// the page fallback of other paths are unchanged.
func TestWebHealthzUnknownPath(t *testing.T) {
	e := newEnv(t, true, `{}`)
	for _, path := range []string{"/healthz/", "/healthz/gone", "/healthz/keeper/x"} {
		if w := e.do("GET", path); w.Code != 404 {
			t.Errorf("%s: %d %q", path, w.Code, w.Body.String())
		}
	}
	if w := e.do("GET", "/healthz"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Errorf("/healthz: %d %q", w.Code, w.Body.String())
	}
	if w := e.do("GET", "/healthz/keeper"); w.Code != 503 {
		t.Errorf("/healthz/keeper with no keeper: %d", w.Code)
	}
	if w := e.do("GET", "/pipeline/x"); w.Code != 200 {
		t.Errorf("page fallback: %d", w.Code)
	}
}
