package web

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// D-496: a built dist is served as is, an unknown path gets index.html (the
// SPA's own routes), and the API stays out of the fallback.
func TestWebServesBuiltSpaWithFallback(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html><title>spa</title>")},
		"assets/app-1.js":  {Data: []byte("console.log(1)")},
		"assets/app-1.css": {Data: []byte("body{}")},
	}
	e := newEnv(t, false, "")
	e.h = New(Options{
		Home: e.home, Socket: e.socket, Build: "b", Clock: clock.NewFake(time.Unix(0, 0)),
		Assets: func() (fs.FS, bool) { return dist, true },
	})
	for path, want := range map[string]string{
		"/":                "<title>spa</title>",
		"/pipeline":        "<title>spa</title>",
		"/requirements/R1": "<title>spa</title>",
		"/assets/app-1.js": "console.log(1)",
	} {
		w := e.do("GET", path)
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("GET %s: %d %q, want %q", path, w.Code, w.Body.String(), want)
		}
	}
	if w := e.do("GET", "/api/nope"); w.Code != 404 {
		t.Errorf("GET /api/nope: %d, want 404", w.Code)
	}
}
