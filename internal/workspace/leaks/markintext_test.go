package leaks

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/privguard"
)

// test:leaks-mark-in-a-commit-message-never-counts (D-709): a message's mark
// hides nothing, a real token format least of all.
func TestLeaksMarkInACommitMessageNeverCounts(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"a token format": "token " + fakeToken(),
		"a generic key":  strings.TrimSuffix(genericLine(), "\n"),
	} {
		for _, mark := range []string{" gitleaks:allow", " # privguard:allow fixture"} {
			r, base := newRepo(t, map[string]string{"a.txt": "a\n", ".privguard/allow.yaml": "reasons:\n  - id: fixture\n"})
			r.git("commit", "-q", "--allow-empty", "-m", "say\n\n"+line+mark)
			found, err := Scanner{}.Scan(context.Background(), r.dir, base, r.git("rev-parse", "HEAD"), "main")
			if err != nil {
				t.Fatal(err)
			}
			said := func(f privguard.Finding) bool { return strings.HasPrefix(f.File, "commit message@") }
			if len(found) == 0 || !said(found[0]) {
				t.Errorf("%s with %q passed: %v", name, mark, found)
			}
		}
	}
}
