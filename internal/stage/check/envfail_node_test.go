package check

import (
	"context"
	"strings"
	"testing"
)

// tsxLog is the shape of the real `npx tsx --test` output of a node project in
// the sandbox (R-pi-agent-lab-17, 2026-12-12, privacy-scrubbed): npm's tar
// extraction warns EPERM, a child process prints a stray "Operation not
// permitted" on its own stdout, and the failing tests are plain assertion
// failures that say nothing about the sandbox.
const tsxLog = "npm warn tar TAR_ENTRY_ERROR EPERM: operation not permitted, open '[redacted:abs-path]'\n" +
	"✔ passes (1.2ms)\n" +
	"mkdir: /runtime: Operation not permitted\n" +
	"✖ start-pi.sh derives the service directory (0.2ms)\n" +
	"✖ folo-login.sh derives the service directory (0.1ms)\n" +
	"ℹ tests 3\nℹ pass 1\nℹ fail 2\n\n" +
	"✖ failing tests:\n\n" +
	"test at tests/start.test.ts:1:107\n" +
	"✖ start-pi.sh derives the service directory (0.2ms)\n" +
	"  AssertionError [ERR_ASSERTION]: The input did not match the regular expression /KEEPER_SERVICE_DIR/u.\n\n" +
	"test at tests/folo.test.ts:3:9\n" +
	"✖ folo-login.sh derives the service directory (0.1ms)\n" +
	"  AssertionError [ERR_ASSERTION]: expected 1 got 2\n"

const tsxEnvOnlyLog = "✖ writes the cache (0.2ms)\n" +
	"ℹ tests 1\nℹ pass 0\nℹ fail 1\n\n" +
	"✖ failing tests:\n\n" +
	"test at tests/cache.test.ts:1:1\n" +
	"✖ writes the cache (0.2ms)\n" +
	"  Error: EPERM: operation not permitted, mkdir '/tmp/cache'\n"

// test:health-env-node-test-split (D-383, D-354): the failing tests of node:test
// output are judged each by its own block, like go tests: a stray sandbox line
// elsewhere in the log does not turn real assertion failures into infra, and a
// log whose every failing test hit the sandbox stays environment-class.
func TestHealthEnvNodeTestSplit(t *testing.T) {
	t.Parallel()
	got := ParseNodeFailures(tsxLog)
	if len(got) != 2 || got[0] != "start-pi.sh derives the service directory" || !strings.Contains(got[1], "folo-login.sh") {
		t.Fatalf("parsed %q, want the two failing test names", got)
	}

	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	head := w.fetchHead()

	h, err := RunHealth(context.Background(), w.env, w.healthReq(head, logCmd(tsxLog)))
	if err != nil || h.OK || h.Env {
		t.Fatalf("health %+v err %v, want a plain failure for assertion failures with a stray EPERM line", h, err)
	}
	if !strings.Contains(h.LogTail, "KEEPER_SERVICE_DIR") {
		t.Errorf("log tail %q lacks the real failure output", h.LogTail)
	}

	h, err = RunHealth(context.Background(), w.env, w.healthReq(head, logCmd(tsxEnvOnlyLog)))
	if err != nil || h.OK || !h.Env {
		t.Fatalf("health %+v err %v, want an environment failure when every failing test hit EPERM", h, err)
	}
	if !strings.HasPrefix(h.Detail, EnvDetailPrefix+"operation not permitted") {
		t.Errorf("detail %q lacks the environment signature", h.Detail)
	}
}

// rootMkdirLog is the real line of R-pi-agent-lab-17 (l0.log, 2026-12-12): a
// project test resolved its service directory from an unset variable and
// created /runtime, which the owner could not write outside the sandbox either.
const rootMkdirLog = "✔ other test (1ms)\nmkdir: /runtime: Operation not permitted\nnot ok 1 - start script\n"

// test:env-signature-unwritable-path (D-386): "operation not permitted" is
// environment-class only when the denied path would be writable by the owner
// outside the sandbox; a path at the filesystem root or under a missing parent
// is the project's own failure. A line without a path keeps the old verdict.
func TestEnvSignatureUnwritablePath(t *testing.T) {
	t.Parallel()
	if sig := EnvSignature(rootMkdirLog); sig != "" {
		t.Errorf("signature %q for a mkdir at the filesystem root, want a project failure", sig)
	}
	for _, line := range []string{
		"mkdir: /no-such-parent-dir/x/y: Operation not permitted",
		"Error: EPERM: operation not permitted, mkdir '/runtime'",
	} {
		if sig := EnvSignature(line); sig != "" {
			t.Errorf("%q gave %q, want a project failure", line, sig)
		}
	}
	for _, line := range []string{
		"mkdir /tmp/pfr-unit: operation not permitted",
		"npm warn tar TAR_ENTRY_ERROR EPERM: operation not permitted, open '[redacted:abs-path]'",
		"cannot do it: Operation not permitted",
	} {
		if sig := EnvSignature(line); sig != "operation not permitted" {
			t.Errorf("%q gave %q, want the sandbox signature", line, sig)
		}
	}
	// One line that could be the sandbox keeps the whole log environment-class.
	if sig := EnvSignature(rootMkdirLog + "mkdir /tmp/x: operation not permitted\n"); sig != "operation not permitted" {
		t.Errorf("mixed log gave %q, want the sandbox signature", sig)
	}
}
