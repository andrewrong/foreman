package checks_test

import (
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
)

// test:checker-records-every-health-check (D-501): each pass over a live
// service with a health URL leaves one check in its health-checks log: a pass
// with the HTTP code, a bad status with its code, no answer with the reason;
// a service that is not running records nothing.
func TestCheckerRecordsEveryHealthCheck(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	s := r.svc("ext")
	r.tick() // not running: no check
	if got := healthlog.ReadChecks(s.Dir); len(got) != 0 {
		t.Fatalf("a stopped service has checks: %+v", got)
	}
	r.live("ext")
	r.tick()
	r.healthy = false
	r.tick()
	r.probeErr = "connection refused"
	r.tick()
	got := healthlog.ReadChecks(s.Dir)
	if len(got) != 3 {
		t.Fatalf("checks = %+v, want one per pass", got)
	}
	if !got[0].OK || got[0].Code != 200 || got[0].Err != "" {
		t.Errorf("pass = %+v", got[0])
	}
	if got[1].OK || got[1].Code != 503 {
		t.Errorf("bad status = %+v", got[1])
	}
	if got[2].OK || got[2].Code != 0 || got[2].Err != "connection refused" {
		t.Errorf("no answer = %+v", got[2])
	}
	if !got[1].At.After(got[0].At) {
		t.Errorf("not in time order: %+v", got)
	}
}
