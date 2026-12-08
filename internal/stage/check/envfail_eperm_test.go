package check

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// pairfobLog is the shape of the real go test output of the pairfob go root in
// the sandbox (2026-12-09, privacy-scrubbed): one test creates a fixed path
// under the denied /tmp and fails with EPERM, two others fail on assertions
// that carry no sandbox message.
const pairfobLog = "--- FAIL: TestServiceInstallWritesUnit (0.00s)\n" +
	"    service_test.go:40: mkdir /tmp/pfr-unit: operation not permitted\n" +
	"--- FAIL: TestMutateFile (0.00s)\n" +
	"    mutate_test.go:112: changed file: invalid workspace path\n" +
	"--- FAIL: TestMutateRejectsSameSizeSameMillisecondReplacement (0.00s)\n" +
	"    mutate_test.go:160: replacement: invalid workspace path\n" +
	"FAIL\nFAIL\texample.test/pairfob/internal/workspace\t0.04s\n"

// test:health-env-sandbox-eperm-split (D-354): a failing test whose own output
// says the sandbox refused it is environment-class; one such line in the log
// does not make the other failing tests environment-class.
func TestHealthEnvSandboxEpermSplit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	head := w.fetchHead()

	h, err := RunHealth(context.Background(), w.env, w.healthReq(head, logCmd(pairfobLog)))
	if err != nil || h.OK || h.Env {
		t.Fatalf("health %+v err %v, want a plain failure for the mixed log", h, err)
	}
	want := []string{"TestMutateFile", "TestMutateRejectsSameSizeSameMillisecondReplacement"}
	if len(h.Failing) != 1 || !slices.Equal(h.Failing[0].Tests, want) {
		t.Errorf("failing %+v, want only %v", h.Failing, want)
	}
	if !strings.Contains(h.LogTail, "invalid workspace path") {
		t.Errorf("log tail %q lacks the real failure output", h.LogTail)
	}

	onlyEperm := "--- FAIL: TestServiceInstallWritesUnit (0.00s)\n    service_test.go:40: mkdir /tmp/pfr-unit: operation not permitted\nFAIL\nFAIL\texample.test/pairfob/cmd\t0.01s\n"
	h, err = RunHealth(context.Background(), w.env, w.healthReq(head, logCmd(onlyEperm)))
	if err != nil || h.OK || !h.Env || len(h.Failing) != 0 {
		t.Fatalf("health %+v err %v, want an environment failure when every failing test hit EPERM", h, err)
	}
	if !strings.HasPrefix(h.Detail, EnvDetailPrefix+"operation not permitted") {
		t.Errorf("detail %q lacks the environment signature", h.Detail)
	}
}
