package leaks

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

const registeredMark = " # gitleaks:allow privguard:allow fixture"

// byPrivguard is sorted without gitleaks, whose findings have tests of their own.
func byPrivguard(t *testing.T, r repo, store *MarkStore, base string) error {
	t.Helper()
	return sortedWith(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo", nil)
}

// passwordLine is a password only privguard's own rules find, with a mark.
func passwordLine(seed, mark string) string {
	return "pass" + `word = "` + fakeValue(seed)[:12] + `"` + mark + "\n"
}

// markedFiles hold one marked line each: what privguard finds by its own rules,
// by gitleaks' ones, by the file it is in, and by the line before.
func markedFiles(seed, mark string) map[string]string {
	return map[string]string{
		"pass.go":   passwordLine(seed, mark),
		"token.txt": rotatedToken(seed) + mark + "\n",
		"conf.yml":  "a: 1\ndb_pass" + "word: " + fakeValue(seed)[:12] + mark + "\n",
	}
}

// padding, put before or behind a line, moves that line and not itself.
const padding = "# one\n# two\n# three\n"

// oldFiles are the files of the default branch, and the same with each marked
// line moved down.
func oldFiles() (old, moved map[string]string) {
	old, moved = markedFiles("old", inlineMark), map[string]string{}
	for name, body := range old {
		old[name], moved[name] = body+padding, padding+body
	}
	return old, moved
}

// rotatedToken is another made-up token per seed.
func rotatedToken(seed string) string {
	token := testkit.FakeToken()
	return token[:4] + rotated(token[4:], len(seed))
}

// test:leaks-old-mark-passes-where-the-line-moves (D-723): a mark the default
// branch has counts for the same line elsewhere in the file, for what it always
// hid and nothing more; changed, or in another file, the line is asked about.
func TestLeaksOldMarkPassesWhereTheLineMoves(t *testing.T) {
	t.Parallel()
	store := &MarkStore{DB: openMeta(t)}
	old, moved := oldFiles()
	mail := fixtureMail + inlineMark + "\n"
	old["mail.txt"] = mail + padding
	r, base := newRepo(t, old)
	r.commit(moved)
	if err := byPrivguard(t, r, store, base); err != nil {
		t.Errorf("moved lines: %v", err)
	}
	at := r.git("rev-parse", "HEAD")
	for name, files := range map[string]map[string]string{
		"changed": markedFiles("newer", inlineMark),
		"renamed": {"pass.go": "", "token.txt": "", "conf.yml": "", "b.go": old["pass.go"], "b.txt": old["token.txt"], "b.yml": old["conf.yml"]},
	} {
		r.git("reset", "-q", "--hard", at)
		r.commit(files)
		if m := marksOnly(t, byPrivguard(t, r, store, base)); len(m.Places()) != 3 {
			t.Errorf("%s: asked about %q", name, m.Places())
		}
	}
	r.git("reset", "-q", "--hard", at)
	r.commit(map[string]string{"mail.txt": padding + mail})
	var refused *privguard.Refusal
	var m *MarkedRefusal
	if err := byPrivguard(t, r, store, base); !errors.As(err, &refused) || errors.As(err, &m) ||
		len(refused.Findings) != 1 || refused.Findings[0].Kind != "email" {
		t.Errorf("an address beside the old mark: %v %+v", err, refused)
	}
}

// test:leaks-new-mark-reaches-the-owner (D-723): whatever privguard makes of a
// new mark, registered or not, the line is asked about, and passes once the
// owner approved it.
func TestLeaksNewMarkReachesTheOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n", allowFile: "reasons:\n  - id: fixture\n    why: made up\n"})
	for name, mark := range map[string]string{"gitleaks": inlineMark, "registered": registeredMark, "unregistered": " # gitleaks:allow privguard:allow other"} {
		store := &MarkStore{DB: openMeta(t)}
		r.git("reset", "-q", "--hard", base)
		r.commit(markedFiles(name, mark))
		q := askedOf(t, store, byPrivguard(t, r, store, base))
		for _, want := range []string{"pass.go 第 1 行", "token.txt 第 1 行", "conf.yml 第 2 行"} {
			if !strings.Contains(q, want) {
				t.Errorf("%s: %q missing from:\n%s", name, want, q)
			}
		}
		if err := store.Approve(ctx, "R-demo-1", "Q-1"); err != nil {
			t.Fatal(err)
		}
		if err := byPrivguard(t, r, store, base); err != nil {
			t.Errorf("%s: approved lines: %v", name, err)
		}
	}
}

// test:leaks-new-registered-reason-is-asked (D-723): a reason a change adds to
// .privguard/allow.yaml is asked about like a new mark, by its id, and lets
// nothing through.
func TestLeaksNewRegisteredReasonIsAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	const head = "reasons:\n  - id: fixture\n    why: made up\n"
	r, base := newRepo(t, map[string]string{allowFile: head})
	r.commit(map[string]string{allowFile: "# note\n" + strings.Replace(head, "made up", "invented", 1)})
	if err := byPrivguard(t, r, store, base); err != nil {
		t.Errorf("no new reason: %v", err)
	}
	r.commit(map[string]string{allowFile: head + "  - id: mine\n    why: trust me\n"})
	r.commit(map[string]string{"pass.go": passwordLine("new", " // gitleaks:allow privguard:allow mine")})
	q := askedOf(t, store, byPrivguard(t, r, store, base))
	for _, want := range []string{"- .privguard/allow.yaml 第 4 行（类型：allow-reason）", "- pass.go 第 1 行", "登记"} {
		if !strings.Contains(q, want) {
			t.Errorf("%q missing from:\n%s", want, q)
		}
	}
	if err := store.Approve(ctx, "R-demo-1", "Q-1"); err != nil {
		t.Fatal(err)
	}
	if err := byPrivguard(t, r, store, base); err != nil {
		t.Errorf("an approved reason: %v", err)
	}
	// Another id on the approved line is another reason, however it is written.
	r.commit(map[string]string{allowFile: head + "  - {id: mine, why: trust me}\n  - {id: \"min\\x65r\", why: x}\n"})
	if m := marksOnly(t, byPrivguard(t, r, store, base)); len(m.Marks) != 1 || m.Marks[0].Line != 5 {
		t.Errorf("another reason: %+v", m.Marks)
	}
	// Without a list that can be read, no reason is registered.
	r.commit(map[string]string{allowFile: head + "  - id: theirs\n"})
	if err := byPrivguard(t, r, store, base); err != nil {
		t.Errorf("a list privguard cannot read: %v", err)
	}
	// The default branch's own reasons are no news to a branch that merges it.
	r.git("checkout", "-q", "main")
	r.commit(map[string]string{allowFile: head + "  - id: theirs\n    why: x\n"})
	r.git("checkout", "-q", "-B", "step", base)
	r.git("merge", "-q", "main", "-m", "merge")
	if err := byPrivguard(t, r, store, base); err != nil {
		t.Errorf("a reason of the default branch: %v", err)
	}
}

// test:leaks-hook-passes-an-old-marked-line (D-723): the commit hook lets a
// marked line of the default branch move, and gives no advice to register one.
func TestLeaksHookPassesAnOldMarkedLine(t *testing.T) { // not parallel: changes directory
	old, moved := oldFiles()
	r, _ := newRepo(t, old)
	r.git("config", "user.name", "a")
	r.git("config", "user.email", "a@users.noreply.example")
	t.Chdir(r.dir)
	hook := func(files map[string]string) (int, string) {
		testkit.WriteFiles(t, r.dir, files)
		r.git("add", "-A")
		var out strings.Builder
		return RunHook(t.Context(), []string{"pre-commit", "main"}, &out), out.String()
	}
	if code, out := hook(moved); code != 0 {
		t.Errorf("moved lines: exit %d, said %q", code, out)
	}
	code, out := hook(map[string]string{"new.go": passwordLine("new", ""), "mail.txt": fixtureMail + "\n"})
	if code != refusedExit || !strings.Contains(out, "password-literal") || !strings.Contains(out, "email") {
		t.Errorf("unmarked values: exit %d, said %q", code, out)
	}
	if strings.Contains(out, "marker") || strings.Contains(out, "reason-id") || !strings.Contains(out, "remove the value") || !strings.Contains(out, "reserved example domain") {
		t.Errorf("the hook teaches a mark, or not what to do: %q", out)
	}
}
