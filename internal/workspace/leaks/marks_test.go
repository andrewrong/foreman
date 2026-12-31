package leaks

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/privguard"
)

// marked is a line gitleaks and privguard both refuse, with the mark that used
// to silence them.
func marked() string { return strings.TrimSuffix(genericLine(), "\n") + " # gitleaks:allow\n" }

// test:leaks-new-allow-mark-does-not-suppress (D-709): a mark a change adds
// hides nothing, in a file or a commit message; one the default branch already
// has on the same line keeps working, and CI's plain scanner still honours it.
func TestLeaksNewAllowMarkDoesNotSuppress(t *testing.T) {
	t.Parallel()
	r, base := newRepo(t, map[string]string{"old.txt": marked()})
	moved := r.commit(map[string]string{"old.txt": "x\n" + marked()})
	if got := r.found(base, "main"); got != "" {
		t.Errorf("a mark of the default branch: %s", got)
	}
	added := r.commit(map[string]string{"new.txt": marked()})
	if got, want := r.found(base, "main"), "new.txt@"+added[:8]+":1: generic-api-key [gitleaks]"; got != want {
		t.Errorf("a new mark: found %q, want %q", got, want)
	}
	r.git("commit", "-q", "--allow-empty", "-m", "say\n\n"+marked())
	if got := r.found(added, "main"); !strings.HasPrefix(got, "commit message@") {
		t.Errorf("a mark in a message: %q", got)
	}
	found, err := Scanner{}.Text(context.Background(), "body\n"+marked())
	if err != nil || len(found) == 0 {
		t.Errorf("a mark in PR text: %v %v", found, err)
	}
	// CI: the plain scanner, so an approved line that keeps its mark passes it.
	bin, err := Binary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "git", "--no-banner", "--log-opts", moved+".."+added, r.dir).CombinedOutput(); err != nil {
		t.Errorf("CI refuses a marked line: %v: %s", err, out)
	}
}

// test:leaks-privguard-allow-does-not-suppress (D-709): what only a new mark
// keeps from privguard is found, registered reason or not.
func TestLeaksPrivguardAllowDoesNotSuppress(t *testing.T) {
	t.Parallel()
	mail := "someone" + "@" + "corp-internal.io"
	old := "a " + mail + " // privguard:allow fixture\n"
	r, base := newRepo(t, map[string]string{"old.txt": old, ".privguard/allow.yaml": "reasons:\n  - id: fixture\n"})
	r.commit(map[string]string{"old.txt": "n\n" + old})
	gate := privguard.PushGate{BuiltinOnly: true}
	marks := func() []string {
		got, err := Marked(context.Background(), gate, r.dir, base, r.git("rev-parse", "HEAD"), "main")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range got {
			out = append(out, f.String())
		}
		return out
	}
	if got := marks(); len(got) != 0 {
		t.Errorf("a mark of the default branch: %v", got)
	}
	added := r.commit(map[string]string{"new.txt": "b " + mail + " // privguard:allow fixture\n"})
	if got, want := marks(), []string{"new.txt@" + added[:8] + ":1: email [P2]"}; !slices.Equal(got, want) {
		t.Errorf("a new mark: %v, want %v", got, want)
	}
	r.git("commit", "-q", "--allow-empty", "-m", "c "+mail+" // privguard:allow fixture")
	if got := marks(); len(got) != 2 || !strings.HasPrefix(got[1], "commit message@") {
		t.Errorf("a mark in a message: %v", got)
	}
}
