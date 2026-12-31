package leaks

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
	_ "modernc.org/sqlite"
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
		got, _, err := Marked(context.Background(), gate, r.dir, base, r.git("rev-parse", "HEAD"), "main")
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

// metaTable stands in for global.db, which this module may not import.
type metaTable struct{ db *sql.DB }

func openMeta(t *testing.T) metaTable {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	return metaTable{db}
}

func (m metaTable) Read(ctx context.Context, f func(*sql.Tx) error) error { return m.Write(ctx, f) }

func (m metaTable) Write(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// test:leaks-marked-lines-are-approved-per-content (D-709): one question for all
// marked lines; an approval lets through that content, in that project, and nothing else.
func TestLeaksMarkedLinesAreApprovedPerContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	value, line := testkit.FakeSecret()
	line = strings.TrimSuffix(line, "\n")
	mail := "someone" + "@" + "corp-internal.io"
	r, base := newRepo(t, map[string]string{"a.txt": "a\n", ".privguard/allow.yaml": "reasons:\n  - id: fixture\n"})
	r.commit(map[string]string{"cfg.txt": marked(), "b.txt": "x\n" + line + " // gitleaks:allow\n"})
	gate := privguard.PushGate{BuiltinOnly: true}
	sortIn := func(project string) error {
		head := r.git("rev-parse", "HEAD")
		found, err := Scanner{}.Scan(ctx, r.dir, base, head, "main")
		if err != nil {
			t.Fatal(err)
		}
		strict, mask, err := Marked(ctx, gate, r.dir, base, head, "main")
		if err != nil {
			t.Fatal(err)
		}
		var refused *privguard.Refusal
		if errors.As(gate.Check(ctx, r.dir, base, head), &refused) {
			found = append(found, refused.Findings...)
		}
		return store.Sort(ctx, project, r.dir, found, strict, mask)
	}
	settle := func() string {
		t.Helper()
		var m *MarkedRefusal
		if !errors.As(sortIn("demo"), &m) {
			t.Fatal("not refused for a mark")
		}
		q, _, err := store.Settle(ctx, "demo", "R-demo-1", m)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	q := settle()
	for _, want := range []string{"项目 demo", "需求 R-demo-1", "cfg.txt 第 1 行", "b.txt 第 2 行", "generic-api-key"} {
		if !strings.Contains(q, want) {
			t.Errorf("%q missing from the question:\n%s", want, q)
		}
	}
	if strings.Contains(q, value) || strings.Contains(q, "api_key") {
		t.Errorf("the value or its line is quoted:\n%s", q)
	}
	if err := store.Approve(ctx, "R-demo-1"); err != nil {
		t.Fatal(err)
	}
	if err := sortIn("demo"); err != nil {
		t.Errorf("approved lines: %v", err)
	}
	listed := strings.Join(store.Listing("demo"), "\n")
	if !strings.Contains(listed, "cfg.txt 第 1 行") || !strings.Contains(listed, "b.txt 第 2 行") || strings.Contains(listed, value) {
		t.Errorf("approvals listed: %q", listed)
	}
	if sortIn("else") == nil {
		t.Error("another project has approved nothing")
	}
	// A changed line is new content, a privguard mark counts no more than
	// gitleaks' one, and a finding without a mark never reaches the owner.
	r.commit(map[string]string{"cfg.txt": line + " # v2 gitleaks:allow\n", "m.txt": mail + " privguard:allow fixture\n"})
	var m *MarkedRefusal
	if err := sortIn("demo"); !errors.As(err, &m) || !m.Only || len(m.Marks) != 2 {
		t.Errorf("changed and privguard-marked lines: %v %+v", err, m.Marks)
	}
	r.commit(map[string]string{"plain.txt": "c " + mail + "\n"})
	if err := sortIn("demo"); !errors.As(err, &m) || m.Only {
		t.Errorf("a finding without a mark: %v %+v", err, m)
	}
	got := lineKinds([]Mark{{File: "a", Line: 1, Kind: "x"}, {File: "a", Line: 1, Kind: "y"}, {File: "b", Line: 2, Kind: "x"}})
	if want := []string{"- a 第 1 行（类型：x、y）", "- b 第 2 行（类型：x）"}; !slices.Equal(got, want) {
		t.Errorf("kinds per line: %q", got)
	}
}

// fakeKey is a private key block that is none, its body made from seed.
func fakeKey(seed, mark string) string {
	dashes := "-----"
	out := dashes + "BEGIN PRIVATE " + "KEY" + dashes + mark + "\n"
	for i := range 3 {
		out += fmt.Sprintf("%x\n", sha256.Sum256(fmt.Appendf(nil, "%s-%d", seed, i)))
	}
	return out + dashes + "END PRIVATE " + "KEY" + dashes + "\n"
}

const inlineMark = " # gitleaks:allow"

// sorted runs both scanners over base..HEAD and sorts them against store.
func sorted(t *testing.T, r repo, store *MarkStore, gate privguard.PushGate, base string) error {
	t.Helper()
	ctx := context.Background()
	head := r.git("rev-parse", "HEAD")
	found, err := Scanner{}.Scan(ctx, r.dir, base, head, "main")
	if err != nil {
		t.Fatal(err)
	}
	strict, mask, err := Marked(ctx, gate, r.dir, base, head, "main")
	if err != nil {
		t.Fatal(err)
	}
	return store.Sort(ctx, "demo", r.dir, found, strict, mask)
}

// test:leaks-marked-block-is-approved-as-a-whole (D-709): a finding of several
// lines is approved as all of them; the same header over another body is asked
// again, in the same file and in another one.
func TestLeaksMarkedBlockIsApprovedAsAWhole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gate := privguard.PushGate{BuiltinOnly: true}
	first := fakeKey("one", inlineMark)
	for name, next := range map[string]map[string]string{
		"the same file, replaced": {"k.pem": fakeKey("two", inlineMark)},
		"the same file, added":    {"k.pem": first + fakeKey("two", inlineMark)},
		"another file":            {"l.pem": fakeKey("two", inlineMark)},
	} {
		store := &MarkStore{DB: openMeta(t)}
		r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
		r.commit(map[string]string{"k.pem": first})
		var m *MarkedRefusal
		if err := sorted(t, r, store, gate, base); !errors.As(err, &m) || !m.Only {
			t.Fatalf("%s: a marked block: %v", name, err)
		}
		if _, _, err := store.Settle(ctx, "demo", "R-demo-1", m); err != nil {
			t.Fatal(err)
		}
		if err := store.Approve(ctx, "R-demo-1"); err != nil {
			t.Fatal(err)
		}
		if err := sorted(t, r, store, gate, base); err != nil {
			t.Fatalf("%s: the approved block: %v", name, err)
		}
		r.commit(next)
		if err := sorted(t, r, store, gate, base); !errors.As(err, &m) {
			t.Errorf("%s: another body passed: %v", name, err)
		}
	}
}

// test:leaks-old-mark-covers-only-its-whole-block (D-709): a mark of the default
// branch keeps working for the block it is on, not for its header line over
// another body.
func TestLeaksOldMarkCoversOnlyItsWholeBlock(t *testing.T) {
	t.Parallel()
	old := fakeKey("one", inlineMark)
	r, base := newRepo(t, map[string]string{"k.pem": old})
	r.commit(map[string]string{"k.pem": "moved\n" + old})
	if got := r.found(base, "main"); got != "" {
		t.Errorf("the block as the default branch has it: %s", got)
	}
	for _, next := range []map[string]string{{"l.pem": fakeKey("two", inlineMark)}, {"k.pem": old + fakeKey("three", inlineMark)}} {
		from := r.git("rev-parse", "HEAD")
		r.commit(next)
		if got := r.found(from, "main"); !strings.Contains(got, "private-key") {
			t.Errorf("another body under the old header: %q", got)
		}
	}
}

// test:leaks-marked-file-name-is-masked (D-709): a listed word in a file name
// is in neither the refusal nor what is kept for the owner.
func TestLeaksMarkedFileNameIsMasked(t *testing.T) {
	t.Parallel()
	const word = "zebrafixtureword"
	terms := filepath.Join(t.TempDir(), "terms")
	testkit.WriteFile(t, terms, word+"\n")
	mail := "someone" + "@" + "corp-internal.io"
	store := &MarkStore{DB: openMeta(t)}
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit(map[string]string{word + ".txt": marked(), word + ".md": mail + " privguard:allow\n", word + ".ini": genericLine()})
	err := sorted(t, r, store, privguard.PushGate{TermsPath: terms}, base)
	var m *MarkedRefusal
	if !errors.As(err, &m) || len(m.Marks) != 2 {
		t.Fatalf("not refused for the marks: %v", err)
	}
	q, _, serr := store.Settle(context.Background(), "demo", "R-demo-1", &MarkedRefusal{Refusal: m.Refusal, Marks: m.Marks, Only: true})
	if serr != nil {
		t.Fatal(serr)
	}
	if got := fmt.Sprintf("%v %+v %s", m.Findings, m.Marks, q); strings.Contains(got, word) {
		t.Errorf("the word is in the report: %s", got)
	}
}
