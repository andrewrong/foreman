package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	stageintegrate "github.com/andrewrong/foreman/internal/stage/integrate"
)

// A pr.body_must_match line that the terms list redacts must make the body
// check fail (the integrate stage then opens no PR and reports l1_fail); it
// must not pass on text that is no longer what the project required.
func TestRedactedRequiredBodyLineFailsBodyMustMatch(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, schema.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, schema.Dir, schema.TermsFile), []byte("acct-alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	must := []string{`^Account: .+$`, `^Req: R-demo-\d+$`}
	body := stageintegrate.JoinBody("Move funds.", "Account: acct-alpha\nReq: R-demo-4")
	if probs, err := stageintegrate.BodyProblems(body, must); err != nil || len(probs) != 0 {
		t.Fatalf("the unredacted body should satisfy the patterns: %v %v", probs, err)
	}
	redacted, n, err := RedactText(home, body)
	if err != nil || n != 1 {
		t.Fatalf("redaction = %d lines, %v", n, err)
	}
	probs, err := stageintegrate.BodyProblems(redacted, must)
	if err != nil || len(probs) != 1 || !strings.Contains(probs[0], "Account") {
		t.Fatalf("problems after redaction = %v, %v; want exactly the Account pattern to fail", probs, err)
	}
}
