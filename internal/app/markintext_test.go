package app

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// test:allow-mark-in-text-never-counts (D-709): the checker of pull request
// texts and merge messages refuses a marked line, with the second scanner or
// with it waived for what privguard knows itself.
func TestAllowMarkInTextNeverCounts(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	testkit.WriteFile(t, TermsPath(home), "fixtureownerword\n")
	a := &App{}
	_, key := testkit.FakeSecret()
	token := "gh" + "p_" + fmt.Sprintf("%x", sha256.Sum256([]byte("not a token")))[:36]
	mail := "someone" + "@" + "corp-internal.io"
	lines := map[string]string{"a generic key": key[:len(key)-1], "a token format": "token " + token, "an address": "from " + mail, "a listed word": "fixtureownerword"}
	for _, waive := range []string{"", "no gitleaks here"} {
		checker := a.textChecker(Config{Home: home, Project: "p", SecretScanWaive: waive})
		for name, line := range lines {
			if waive != "" && name == "a generic key" {
				continue // only gitleaks knows it
			}
			for _, mark := range []string{" gitleaks:allow", " // privguard:allow fixture"} {
				if out, _, err := checker.Check("merge: add the client\n\n" + line + mark + "\n"); err == nil {
					t.Errorf("waived %q, %s with %q passed: %s", waive, name, mark, out.String())
				}
			}
		}
	}
}
