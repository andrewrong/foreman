package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// test:rehearse-route-does-not-block-others (D-425): a rehearsal runs for
// minutes inside its request; the daemon serves other routes meanwhile.
func TestRehearseRouteDoesNotBlockOthers(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	src := Source{
		Rehearse: func(context.Context, string) (string, error) {
			close(started)
			<-release
			return "done", nil
		},
		Onboard: func(context.Context, string) (string, error) { return "quick", nil },
	}
	srv := httptest.NewServer(src.Handler())
	defer srv.Close()
	slow := make(chan string, 1)
	go func() {
		r, err := http.Post(srv.URL+RehearsePath, "application/json", strings.NewReader(`{"project":"p"}`))
		if err != nil {
			slow <- err.Error()
			return
		}
		defer r.Body.Close()
		slow <- r.Status
	}()
	<-started
	r, err := http.Post(srv.URL+OnboardPath, "application/json", strings.NewReader(`{"project":"p"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Errorf("another route during a running rehearsal: %s", r.Status)
	}
	close(release)
	if got := <-slow; !strings.HasPrefix(got, "200") {
		t.Errorf("rehearsal reply: %q", got)
	}
}
