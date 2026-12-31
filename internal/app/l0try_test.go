package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

const tryLog = `=== RUN   TestNet
--- FAIL: TestNet (0.00s)
    net_test.go:9: dial tcp: lookup example.com: no such host
=== RUN   TestSum
--- FAIL: TestSum (0.00s)
    sum_test.go:5: got 3, want 4
FAIL
FAIL	example.test/alpha	0.01s
=== RUN   TestPort
--- FAIL: TestPort (0.00s)
    port_test.go:7: listen tcp :8080: bind: address already in use
FAIL
FAIL	example.test/beta	0.01s
`

// A timeout is an infra result: the report prints it as a timeout (never an
// empty "环境类失败（）") and shows the redacted log tail, so the owner sees how
// far the run got.
func TestL0TryTimeoutShowsLogTailNotEmptyEnvClass(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	p := r.app.Projects[0]
	p.try = func(context.Context, []string) (stagecheck.Health, error) {
		return stagecheck.Health{Head: "c3c3c3c3c3c3c3c3c3", Env: true, Detail: `L0 command "env" timed out after 2m0s (l0_budget.timeout)`,
			LogTail: "PATH=/usr/bin\nHOME=/work\nstill going at step 7"}, nil
	}
	out, err := r.app.L0Try(context.Background(), "a", []string{"env"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"退出码：1", "超时：", "timed out after 2m0s", "still going at step 7"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"环境类失败", "0 个包，0 个测试"} {
		if strings.Contains(out, bad) {
			t.Errorf("output has %q:\n%s", bad, out)
		}
	}
}

// A failure whose log names no failing package still shows the log tail.
func TestL0TryUnparsedFailureShowsLogTail(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	r.app.Projects[0].try = func(context.Context, []string) (stagecheck.Health, error) {
		return stagecheck.Health{Head: "c3c3c3c3c3c3c3c3c3", LogTail: "make: *** [build] Error 2"}, nil
	}
	out, err := r.app.L0Try(context.Background(), "a", []string{"make"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "make: *** [build] Error 2") {
		t.Errorf("log tail missing:\n%s", out)
	}
}

// test:l0-try-collects-all-failures-without-side-effects (D-324): `foreman l0
// try` runs the candidate command on the default-branch head and prints, from
// the one run, the verdict with its exit code, EVERY failing package and test
// and the H1..H3 class and hint of each; it only reads: no health record, no
// requirement, no breaker trip, and the command that ran is the one given.
func TestL0TryCollectsAllFailuresWithoutSideEffects(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	ctx := context.Background()
	var ran [][]string
	p := r.app.Projects[0]
	p.try = func(_ context.Context, argv []string) (stagecheck.Health, error) {
		ran = append(ran, argv)
		return stagecheck.Health{Head: "c3c3c3c3c3c3c3c3c3", Command: argv, Env: true, EnvSig: "net", LogTail: tryLog, Detail: "go test failed",
			Failing: []stagecheck.PkgFailure{{Pkg: "example.test/alpha", Tests: []string{"TestNet", "TestSum"}}, {Pkg: "example.test/beta", Tests: []string{"TestPort"}}}}, nil
	}

	out, err := r.app.L0Try(ctx, "a", []string{"go", "test", "./..."})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go test ./...", "c3c3c3c3c3c3", "退出码：1", "example.test/alpha", "TestNet", "TestSum", "example.test/beta", "TestPort",
		"H2", "tests must not use the network", "H3", "do not bind a fixed port"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if len(ran) != 1 || strings.Join(ran[0], " ") != "go test ./..." {
		t.Errorf("ran %v, want the given command once", ran)
	}

	if last := p.health.Last(); last != nil {
		t.Errorf("l0 try wrote a health record: %+v", last)
	}
	if n := len(r.requirements()); n != 0 {
		t.Errorf("l0 try made %d requirements", n)
	}
	if reason := r.brk.Reason(); reason != "" {
		t.Errorf("l0 try tripped the breaker: %q", reason)
	}

	// A passing run says so with exit code 0; a run that cannot be made is an error.
	p.try = func(context.Context, []string) (stagecheck.Health, error) {
		return stagecheck.Health{OK: true, Head: "d4d4d4d4d4d4d4"}, nil
	}
	if out, err = r.app.L0Try(ctx, "a", []string{"true"}); err != nil || !strings.Contains(out, "退出码：0") {
		t.Errorf("passing run: %q %v", out, err)
	}
	p.try = func(context.Context, []string) (stagecheck.Health, error) {
		return stagecheck.Health{}, errors.New("sandbox down")
	}
	if _, err = r.app.L0Try(ctx, "a", []string{"true"}); err == nil || !strings.Contains(err.Error(), "sandbox down") {
		t.Errorf("unrunnable: %v", err)
	}
	if _, err = r.app.L0Try(ctx, "nope", []string{"true"}); err == nil {
		t.Error("unknown project accepted")
	}
	if _, err = r.app.L0Try(ctx, "a", nil); err == nil {
		t.Error("empty command accepted")
	}
}
