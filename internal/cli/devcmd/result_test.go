package devcmd_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/cli/clitest"
)

func TestResultCheckCommandExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	good := clitest.WriteResult(t, clitest.ValidResult)
	if code := run([]string{"result", "check", good}, &out, &errb); code != 0 {
		t.Fatalf("valid file: exit %d, %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "will be dropped") {
		t.Errorf("the dropped discovery is not reported as a warning: %q", errb.String())
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"result", "check", clitest.WriteResult(t, clitest.InvalidResult)}, &out, &errb); code != 1 {
		t.Fatalf("invalid file: exit %d", code)
	}
	if !strings.Contains(errb.String(), "40-character") {
		t.Errorf("message not readable: %q", errb.String())
	}
	errb.Reset()
	if code := run([]string{"result", "check", clitest.WriteResult(t, "")}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "missing") {
		t.Errorf("missing file: exit %d, %q", code, errb.String())
	}
	if code := run([]string{"result", "check"}, &out, &errb); code != 2 {
		t.Errorf("no path: exit %d, want 2", code)
	}
}
