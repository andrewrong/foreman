package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// test:web-keeper-health-access (D-728): the access rules of /healthz/keeper
// are those of /healthz.
func TestWebKeeperHealthAccess(t *testing.T) {
	e := newEnv(t, false, "")
	for _, method := range []string{"GET", "HEAD", "POST", "OPTIONS"} {
		for _, remote := range []string{"127.0.0.1:5000", "192.0.2.7:5000"} {
			code := func(path string) int {
				req := httptest.NewRequest(method, path, nil)
				req.RemoteAddr = remote
				rec := httptest.NewRecorder()
				e.h.ServeHTTP(rec, req)
				return rec.Code
			}
			plain, keeper := code("/healthz"), code("/healthz/keeper")
			want := plain
			if plain == http.StatusOK && (method == "GET" || method == "HEAD") {
				want = http.StatusServiceUnavailable // allowed in, and there is no keeper
			}
			if keeper != want {
				t.Errorf("%s from %s: /healthz = %d, /healthz/keeper = %d, want %d", method, remote, plain, keeper, want)
			}
		}
	}
}
