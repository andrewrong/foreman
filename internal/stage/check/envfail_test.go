package check

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"testing"
)

// pgLog is the failing output of `go test -tags pg ./...` in a sandbox that
// cannot download the embedded Postgres binaries (real event 2026-12-05): every
// pg package fails with the same line. example.test/mixed also has a real
// assertion failure.
const pgLog = "--- FAIL: TestOpenStore (0.01s)\n" +
	"    pg_test.go:21: start embedded postgres: initdb template: unable to connect to https://repo1.maven.org/maven2\n" +
	"FAIL\nFAIL\texample.test/db\t0.02s\n" +
	"--- FAIL: TestOpenPool (0.01s)\n" +
	"    pool_test.go:11: start embedded postgres: initdb template: unable to connect to https://repo1.maven.org/maven2\n" +
	"--- FAIL: TestSum (0.00s)\n" +
	"    sum_test.go:9: Sum(1, 2) != 3\n" +
	"FAIL\nFAIL\texample.test/mixed\t0.03s\n"

func logCmd(log string) []string {
	// base64 keeps the log out of the command line, which the stage echoes into its own log.
	return []string{"sh", "-c", "echo " + base64.StdEncoding.EncodeToString([]byte(log)) + " | base64 -d; exit 1"}
}

// healthFailure runs the health check on a command printing log and wants a failure.
func healthFailure(t *testing.T, w *world, head, log string) Health {
	t.Helper()
	h, err := RunHealth(context.Background(), w.env, w.healthReq(head, logCmd(log)))
	if err != nil || h.OK {
		t.Fatalf("health %+v err %v, want a failure", h, err)
	}
	return h
}

// test:health-env-failure-split (D-320): a package whose failing tests all
// carry an environment signature is environment-class; a test with a real
// assertion failure is not, even in a package that also has environment ones.
func TestHealthEnvFailureSplit(t *testing.T) {
	t.Parallel()
	fails := ParseGoFailures(pgLog)
	real, sig := SplitEnvFailures(pgLog, fails)
	if sig != "unable to connect to" {
		t.Errorf("signature %q, want %q", sig, "unable to connect to")
	}
	if len(real) != 1 || real[0].Pkg != "example.test/mixed" || !slices.Equal(real[0].Tests, []string{"TestSum"}) {
		t.Errorf("real failures %+v, want only TestSum of example.test/mixed", real)
	}
	for _, line := range []string{
		"dial tcp: lookup repo1.maven.org: no such host",
		"dial tcp: lookup example.test: i/o timeout",
		"Get \"https://x\": proxyconnect tcp: connection refused",
		"read: connection refused",
		"tls: handshake failure",
		"Proxy CONNECT aborted: 403 Forbidden by proxy",
	} {
		if envTestSignature("    x_test.go:1: "+line) == "" {
			t.Errorf("%q is not environment-class", line)
		}
	}
	if s := envTestSignature("    x_test.go:1: got 3 want 4"); s != "" {
		t.Errorf("an assertion failure matched %q", s)
	}
}

// D-320 through the health check: a log whose every failing package is
// environment-class is an environment verdict with no failing tests to
// repair; the mixed package keeps its real test.
func TestHealthEnvVerdictFromNetworkFailure(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	head := w.fetchHead()

	onlyPg := "--- FAIL: TestOpenStore (0.01s)\n    pg_test.go:21: start embedded postgres: initdb template: unable to connect to https://repo1.maven.org/maven2\nFAIL\nFAIL\texample.test/db\t0.02s\n"
	if h := healthFailure(t, w, head, onlyPg); !h.Env || len(h.Failing) != 0 || h.EnvSig != "unable to connect to" {
		t.Fatalf("health %+v, want an environment failure with its signature and no failing tests", h)
	} else if !strings.HasPrefix(h.Detail, EnvDetailPrefix+"unable to connect to") {
		t.Errorf("detail %q lacks the environment signature", h.Detail)
	}
}

// buildFailLog: one package fails on the network, another does not build and
// names no test.
const buildFailLog = "--- FAIL: TestOpenStore (0.01s)\n" +
	"    pg_test.go:21: start embedded postgres: initdb template: unable to connect to https://repo1.maven.org/maven2\n" +
	"FAIL\nFAIL\texample.test/db\t0.02s\n" +
	"FAIL\texample.test/broken [build failed]\n"

// test:health-env-build-fail-is-real (D-320 3/4): a failing package that
// names no test (build failure, TestMain, panic outside a test) is a real
// failure; it must never be swallowed because another package is network-class.
func TestHealthEnvBuildFailIsReal(t *testing.T) {
	t.Parallel()
	// The splitter itself: a package without parsed tests stays real.
	fails := []PkgFailure{{Pkg: "example.test/db", Tests: []string{"TestOpenStore"}}, {Pkg: "example.test/broken"}}
	real, sig := SplitEnvFailures(pgLog, fails)
	if sig == "" || len(real) != 1 || real[0].Pkg != "example.test/broken" {
		t.Errorf("real %+v sig %q, want only example.test/broken kept", real, sig)
	}

	// Through the health check with the log.
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	head := w.fetchHead()
	if h := healthFailure(t, w, head, buildFailLog); h.Env || h.EnvSig != "" {
		t.Fatalf("health %+v, want a plain (non-environment) failure without EnvSig", h)
	}
}
