package policy

import (
	"os"
	"strings"
	"testing"
)

// test:go-tmpdir-follows-run-tmpdir (D-499): the child environment sets
// GOTMPDIR to the session's TMPDIR, so go's compile intermediates and test
// binaries stay in the Run's own directory whatever the caller's go env says;
// a credential cannot override it.
func TestGoTmpdirFollowsRunTmpdir(t *testing.T) {
	f := newFixture(t)
	short := f.p("s")
	if err := os.MkdirAll(short, 0o700); err != nil {
		t.Fatal(err)
	}
	f.in.ShortTmp = short
	p := mustNew(t, f.in)
	env := p.Env()
	if got := envOf(env, "GOTMPDIR"); got != short {
		t.Errorf("GOTMPDIR = %q, want %q", got, short)
	}
	if got := envOf(env, "TMPDIR"); got != short {
		t.Errorf("TMPDIR = %q, want %q", got, short)
	}

	f.in.ShortTmp = ""
	p = mustNew(t, f.in)
	if got := envOf(p.Env(), "GOTMPDIR"); got != f.in.RunTmp {
		t.Errorf("without a short dir GOTMPDIR = %q, want RunTmp %q", got, f.in.RunTmp)
	}

	f.in.TestCreds = append(f.in.TestCreds, TestCred{Name: "GOTMPDIR", Value: "/elsewhere"})
	if _, err := New(f.in); err == nil {
		t.Error("a credential named GOTMPDIR was accepted")
	}
}

func envOf(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}
