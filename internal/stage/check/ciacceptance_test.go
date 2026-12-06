package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:acceptance-ci-deferred-in-check (D-296): a verify=ci item is never run by
// the check stage. The check passes (or fails) on the executable items alone and
// its note lists the CI item as deferred to CI, with the job that will judge it.
func TestAcceptanceCiDeferredInCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	r := w.req()
	r.Acceptance = []AcceptanceItem{{ID: "A1", Command: "true"}}
	r.CIItems = []CIItem{{ID: "A2", Jobs: []string{"test-pg"}}}
	ev, err := Run(ctx, w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
	for _, want := range []string{"A1 pass (exit 0)", "A2 deferred to CI (test-pg)"} {
		if !strings.Contains(ev.Note, want) {
			t.Errorf("note %q lacks %q", ev.Note, want)
		}
	}

	r.Acceptance = nil // an all-CI requirement still lists what was deferred
	ev, err = Run(ctx, w.env, r)
	if err != nil || ev.Name != model.EventCheckPass || !strings.Contains(ev.Note, "A2 deferred to CI (test-pg)") {
		t.Fatalf("event %+v, %v; want check_pass noting A2 deferred", ev, err)
	}
}

// test:red-green-exempts-ci-covers (D-296): a covers test of an item verified by
// CI sits in a build-tagged file L0 does not run; the gate does not report it
// (D-295 reports it for an item L0 should have judged).
func TestRedGreenExemptsCiCovers(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"pg_test.go": pgTaggedTest})
	r := w.redGreenReq("A1")
	ev, err := Run(context.Background(), w.env, r)
	wantWarning(t, ev, err, "TestPgSum", "not run by L0") // D-300: without the exemption the proof warns
	r.CIItems = []CIItem{{ID: "A1", Jobs: []string{"test-pg"}}}
	ev, err = Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass || strings.Contains(ev.Note, RedGreenWarning) {
		t.Fatalf("event %+v, %v; want a clean check_pass, the tagged test belongs to a CI item", ev, err)
	}
}

// test:envclass-db-dial (D-296): a log that says the test could not reach a
// database or other service (dial unix/tcp, no such file or connection refused)
// is an environment failure, so it is infra and not a code failure to repair.
func TestEnvclassDbDial(t *testing.T) {
	t.Parallel()
	for _, log := range []string{
		"dial unix /var/run/postgresql/.s.PGSQL.5432: connect: no such file or directory",
		"failed to connect: dial tcp 127.0.0.1:5432: connect: connection refused",
		"Get \"x\": dial tcp [::1]:6379: connect: Connection refused",
	} {
		if EnvSignature(log) == "" {
			t.Errorf("no environment signature for %q", log)
		}
	}
	if sig := EnvSignature("dial tcp 10.0.0." + "1:443: i/o timeout"); sig != "" {
		t.Errorf("a timeout is not classified as environment: %q", sig)
	}
	w := newWorld(t)
	w.commit(map[string]string{"extra.go": "package sum\n"})
	r := w.req()
	r.Commands = [][]string{{"sh", "-c", "echo 'dial unix /var/run/postgresql/.s.PGSQL.5432: connect: no such file or directory'; exit 1"}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventInfra || !strings.HasPrefix(ev.Detail, EnvDetailPrefix) {
		t.Fatalf("event %+v err %v, want an environment infra event", ev, err)
	}
}
