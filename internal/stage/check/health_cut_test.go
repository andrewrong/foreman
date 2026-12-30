package check

import (
	"context"
	"testing"
	"time"
)

// test:health-timeout-spares-fuse (D-694): the health verdict says structurally
// that a command was killed or cut at its limit.
func TestHealthTimeoutSparesFuse(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	head := w.fetchHead()
	h, err := RunHealth(context.Background(), w.env, w.healthReq(head, []string{"sh", "-c", "kill -9 $$"}))
	if err != nil || !h.Env || !h.Killed || h.TimedOut != 0 {
		t.Fatalf("killed command: %+v err %v", h, err)
	}
	// A limit that has already passed cuts the command at once, on no real clock.
	w.env.L0Timeout = time.Nanosecond
	h, err = RunHealth(context.Background(), w.env, w.healthReq(head, []string{"sh", "-c", "true"}))
	if err != nil || !h.Env || h.TimedOut != time.Nanosecond || h.Killed {
		t.Fatalf("timed-out command: %+v err %v", h, err)
	}
}

// A toolchain warning about its own cache is never the environment cause, even
// next to a failing test (D-694).
func TestEnvSignatureIgnoresHarmlessWarnings(t *testing.T) {
	log := "go: writing stat cache: open /m/cache/download/x/@v/v1.info: operation not permitted\n--- FAIL: TestSum\n"
	if sig := EnvSignature(log); sig != "" {
		t.Errorf("signature %q from a harmless warning", sig)
	}
	if sig := EnvSignature(log + "listen tcp: bind: operation not permitted\n"); sig != "operation not permitted" {
		t.Errorf("a real refusal next to the warning: %q", sig)
	}
}
