package leaks

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

// The fake values are built here, so the repository holds none.
func fakeToken() string {
	sum := sha256.Sum256([]byte("foreman fake token"))
	return "gh" + "p_" + strings.NewReplacer("-", "a", "_", "b").Replace(base64.RawURLEncoding.EncodeToString(sum[:])[:36])
}

const fakeKeyHeader = "-----BEG" + "IN RSA PRIV" + "ATE KEY-----"

const fakeWord = "zebrafishplan"

func noise(n int) string {
	b := make([]byte, n)
	src := rand.NewChaCha8([32]byte{7})
	_, _ = src.Read(b)
	return "\x89PNG\r\n\x1a\n" + string(b)
}

func wordList(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "list.txt")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// commits is Commits over base..HEAD as one "file kind" list.
func (r repo) commits(gate privguard.PushGate, revs ...string) string {
	r.t.Helper()
	got, err := Commits(context.Background(), gate, []string{"a <a@users.noreply.example>"}, r.dir, revs...)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, f := range got {
		name, _, _ := strings.Cut(f.File, "@")
		out = append(out, name+" "+f.Kind)
	}
	return strings.Join(out, "\n")
}

// test:leaks-raw-bytes-of-every-blob (D-708): a token, a key header or a listed
// word is found in the bytes of a file whatever its name, and random bytes and
// what a file already held are not.
func TestLeaksRawBytesOfEveryBlob(t *testing.T) {
	t.Parallel()
	gate := privguard.PushGate{TermsPath: wordList(t, fakeWord+"\n")}
	r, base := newRepo(t, map[string]string{"held.png": "\x00" + fakeToken() + "\x00"})
	r.commit(map[string]string{"real.png": noise(60000), "held.png": "\x00" + fakeToken() + "\x00\x01more"})
	if got := r.commits(gate, "HEAD", "^"+base); got != "" {
		t.Errorf("harmless binaries refused: %s", got)
	}
	start := r.git("rev-parse", "HEAD")
	r.commit(map[string]string{
		"logo.png":  "\x00\x00" + fakeToken() + "\x00",
		"font.woff": "wOFF\x00\x1f" + fakeKeyHeader + "\x00",
		"s.mp3":     "ID3\x00\x00" + fakeWord + "\x00",
	})
	// The value is gone again: the commit that held it is still pushed.
	r.commit(map[string]string{"logo.png": "\x00", "font.woff": "\x00", "s.mp3": "\x00"})
	want := "font.woff private-key\nlogo.png github-pat\ns.mp3 owner-literal"
	if got := r.commits(gate, "HEAD", "^"+start); got != want {
		t.Errorf("found %q, want %q", got, want)
	}
	// The session hook holds no list, yet knows the fixed shapes.
	if got := r.commits(privguard.PushGate{BuiltinOnly: true}, "HEAD", "^"+start); got != "font.woff private-key\nlogo.png github-pat" {
		t.Errorf("built-in only found %q", got)
	}
}

// commitObject writes a commit object by hand on top of HEAD and moves HEAD to
// it: headers are added after the committer line.
func (r repo) commitObject(author, headers, message string) {
	r.t.Helper()
	tree, parent := r.git("rev-parse", "HEAD^{tree}"), r.git("rev-parse", "HEAD")
	own := "a <a@users.noreply.example>"
	if author == "" {
		author = own
	}
	at := " 1700000000 +0000\n"
	raw := "tree " + tree + "\nparent " + parent + "\nauthor " + author + at + "committer " + own + at + headers + "\n" + message
	p := filepath.Join(r.t.TempDir(), "c")
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git("reset", "-q", "--soft", r.git("hash-object", "-t", "commit", "-w", "--literally", p))
}

// test:leaks-refuses-hidden-text (D-708): a commit is refused when it has a
// control character, a header foreman does not write (a signature included) or
// an identity that is not a configured one.
func TestLeaksRefusesHiddenText(t *testing.T) {
	t.Parallel()
	r, _ := newRepo(t, map[string]string{"a.txt": "a\n"})
	sig := "gpgsig -----BEGIN PGP SIGNATURE-----\n \n iQIzBAABCgAdFiEE\n -----END PGP SIGNATURE-----\n"
	for _, c := range []struct{ name, author, headers, message, want string }{
		{"CRLF and tabs", "", "", "subject\r\n\r\n\tbody\n", ""},
		{"record separator", "", "", "subject\n\nbody\x1ehidden\n", "control-character"},
		{"lone carriage return", "", "", "subject\rhidden\n", "control-character"},
		{"extra header", "", "note " + fakeWord + "\n", "s\n", "commit-header"},
		{"mergetag", "", "mergetag object 0\n " + fakeWord + "\n", "s\n", "commit-header"},
		{"signature", "", sig, "s\n", "commit-header"},
		{"encoding", "", "encoding latin1\n", "s\n", "commit-header"},
		{"other name", "b <a@users.noreply.example>", "", "s\n", "commit-identity"},
		{"words in the address", "a <" + fakeWord + "@users.noreply.example>", "", "s\n", "commit-identity"},
	} {
		before := r.git("rev-parse", "HEAD")
		r.commitObject(c.author, c.headers, c.message)
		got := r.commits(privguard.PushGate{BuiltinOnly: true}, "HEAD", "^"+before)
		if _, kind, _ := strings.Cut(got, " "); kind != c.want {
			t.Errorf("%s: found %q, want %q", c.name, got, c.want)
		}
	}
}

// test:leaks-messages-are-scanned (D-708): what a commit message says is scanned
// as the files are, so a secret in a PR-Body trailer does not reach the squash.
func TestLeaksMessagesAreScanned(t *testing.T) {
	t.Parallel()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.git("commit", "-q", "--allow-empty", "-m", "s\n\nPR-Body: "+strings.TrimSpace(genericLine()))
	head := r.git("rev-parse", "HEAD")
	want := "commit message@" + head[:8] + ":3: generic-api-key [gitleaks]"
	if got := r.found(base, ""); got != want {
		t.Errorf("found %q, want %q", got, want)
	}
}

// test:leaks-merge-only-content (D-708): what only a merge commit holds is
// found even when a later commit removes it.
func TestLeaksMergeOnlyContent(t *testing.T) {
	t.Parallel()
	r, _ := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.git("checkout", "-q", "main")
	r.commit(map[string]string{"main.txt": "m\n"})
	r.git("checkout", "-q", "step")
	start := r.commit(map[string]string{"new.txt": "n\n"})
	r.git("merge", "-q", "--no-ff", "--no-commit", "main")
	merge := r.commit(map[string]string{"cfg.txt": genericLine()})
	r.commit(map[string]string{"cfg.txt": "none\n"})
	if got, want := r.found(start, "main"), "cfg.txt@"+merge[:8]+":1: generic-api-key [gitleaks]"; got != want {
		t.Errorf("found %q, want %q", got, want)
	}
}

// Blank lines at the top of a file do not shift the line a finding is compared
// on: what a merge adds is not taken for what a parent had (D-708).
func TestLeaksKnownComparesExactLines(t *testing.T) {
	t.Parallel()
	held := "\n\n\none\ntwo\nthree\n"
	r, _ := newRepo(t, map[string]string{"cfg.txt": held})
	r.git("checkout", "-q", "main")
	r.commit(map[string]string{"main.txt": "m\n"})
	r.git("checkout", "-q", "step")
	start := r.commit(map[string]string{"new.txt": "n\n"})
	r.git("merge", "-q", "--no-ff", "--no-commit", "main")
	merge := r.commit(map[string]string{"cfg.txt": "\n\n\n" + genericLine() + "\none\ntwo\nthree\n"})
	r.commit(map[string]string{"cfg.txt": held})
	if got, want := r.found(start, "main"), "cfg.txt@"+merge[:8]+":4: generic-api-key [gitleaks]"; got != want {
		t.Errorf("found %q, want %q", got, want)
	}
}

// test:leaks-word-lists-must-be-there (D-708): without the global list, or with
// an unreadable project list, the gate stops and names the file only.
func TestLeaksWordListsMustBeThere(t *testing.T) {
	t.Parallel()
	good, empty := wordList(t, "# c\n"+fakeWord+"\n"), wordList(t, "# only a comment\n\n")
	bom := wordList(t, "\xef\xbb\xbf"+fakeWord+"\nother\n")
	gone := filepath.Join(t.TempDir(), "gone.txt")
	dir := t.TempDir()
	for name, c := range map[string]struct{ global, project, names string }{
		"both fine":          {good, good, ""},
		"no project list":    {good, gone, ""},
		"empty project list": {good, empty, ""},
		"global missing":     {gone, good, "config/sensitive-terms.txt"},
		"global empty":       {empty, good, "config/sensitive-terms.txt"},
		"global a directory": {dir, good, "config/sensitive-terms.txt"},
		"project unreadable": {good, dir, "config/projects/p.terms.txt"},
		"global with a BOM":  {bom, good, "config/sensitive-terms.txt"},
		"project with a BOM": {good, bom, "config/projects/p.terms.txt"},
	} {
		err := CheckLists(privguard.PushGate{TermsPath: c.global, ProjectTermsPath: c.project}, "p")
		switch {
		case c.names == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.names != "" && (err == nil || !strings.Contains(err.Error(), c.names) || strings.Contains(err.Error(), filepath.Dir(c.global))):
			t.Errorf("%s: error %v, want one naming %s and no path", name, err, c.names)
		}
	}
	if err := CheckLists(privguard.PushGate{BuiltinOnly: true}, "p"); err != nil {
		t.Errorf("the hook reads no list: %v", err)
	}
}

// test:leaks-pr-text-is-scanned (D-708): text bound for GitHub passes the
// privacy checker and gitleaks, or is not sent.
func TestLeaksPrTextIsScanned(t *testing.T) {
	t.Parallel()
	c := Checker{Inner: privguard.SecretsChecker{}, Scanner: Scanner{}}
	if got, _, err := c.Check("Title\n\nplain body\n"); err != nil || got.String() != "Title\n\nplain body\n" {
		t.Errorf("clean text: %q, %v", got.String(), err)
	}
	if got, _, err := c.Check("body\n" + genericLine()); err == nil || got.String() != "" || strings.Contains(err.Error(), strings.TrimSpace(genericLine())) {
		t.Errorf("a secret: %q, %v", got.String(), err)
	}
}

// Only a finding is a refusal; a scanner that cannot run is not, and a clean
// text is scanned once however often it is asked about (D-708).
func TestLeaksPrTextTroubleAndCache(t *testing.T) {
	t.Parallel()
	calls := filepath.Join(t.TempDir(), "calls")
	real := Scanner{}.argv(context.Background())
	counted := Scanner{Clean: &sync.Map{}, Argv: append([]string{"/bin/sh", "-c", `echo >>"$0"; exec "$@"`, calls}, real...)}
	c := Checker{Inner: privguard.SecretsChecker{}, Scanner: counted}
	var refused *privguard.Refusal
	for range 3 {
		if _, _, err := c.Check("plain body\n"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Check("body\n" + genericLine()); !errors.As(err, &refused) {
			t.Fatalf("a secret is not a refusal: %v", err)
		}
	}
	if b, _ := os.ReadFile(calls); len(b) != 4 { // the clean text once, the finding every time
		t.Errorf("%d scanner runs, want 4", len(b))
	}
	broken := Checker{Inner: privguard.SecretsChecker{}, Scanner: Scanner{Clean: &sync.Map{}, Argv: []string{"/bin/sh", "-c", "exit 1"}}}
	for range 2 {
		refused = nil
		if got, _, err := broken.Check("plain body\n"); err == nil || errors.As(err, &refused) || got.String() != "" {
			t.Errorf("a scanner that fails: %q, %v", got.String(), err)
		}
	}
}

// A submodule replaced by a file at its path is scanned as a new file (D-708).
func TestLeaksSubmoduleReplacedByFile(t *testing.T) {
	t.Parallel()
	r, _ := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",sub")
	r.git("-c", "user.name=a", "-c", "user.email=a@users.noreply.example", "commit", "-q", "-m", "link")
	linked := r.git("rev-parse", "HEAD")
	r.git("update-index", "--force-remove", "sub")
	r.commit(map[string]string{"sub": "\x00" + fakeToken() + "\x00"})
	if got := r.commits(privguard.PushGate{BuiltinOnly: true}, "HEAD", "^"+linked); got != "sub github-pat" {
		t.Errorf("found %q", got)
	}
}

// A file over the size limit is never read into memory (D-708). Not parallel:
// it counts what the process allocates.
func TestLeaksOversizedBlobIsNotRead(t *testing.T) {
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit(map[string]string{"big.bin": strings.Repeat("\x00", 32<<20)})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	r.commits(privguard.PushGate{BuiltinOnly: true}, "HEAD", "^"+base)
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 16<<20 {
		t.Errorf("allocated %d bytes for a file that is refused by size", n)
	}
}

// test:leaks-commit-hook-reads-raw-bytes (D-708): the commit hook refuses a token
// in a file named like an image.
func TestLeaksCommitHookReadsRawBytes(t *testing.T) {
	r, _ := newRepo(t, map[string]string{"a.txt": "a\n"})
	if err := os.WriteFile(filepath.Join(r.dir, "logo.png"), []byte("\x00"+fakeToken()+"\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.git("add", "-A")
	r.git("config", "user.name", "a")
	r.git("config", "user.email", "a@users.noreply.example")
	t.Chdir(r.dir)
	var out strings.Builder
	if code := RunHook(context.Background(), []string{"pre-commit", "main"}, &out); code != refusedExit || !strings.Contains(out.String(), "logo.png:0: github-pat") {
		t.Errorf("exit %d, said %q", code, out.String())
	}
}

// test:leaks-hook-says-how-past-a-marked-line (D-709): the hook refuses a marked
// line, approved or not, so it says when a rewrite may go past it.
func TestLeaksHookSaysHowPastAMarkedLine(t *testing.T) {
	r, _ := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.git("config", "user.name", "a")
	r.git("config", "user.email", "a@users.noreply.example")
	bin, err := Binary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	session := t.TempDir() // the session's PATH holds gitleaks under this name
	if err := os.Symlink(bin, filepath.Join(session, SessionName)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", session+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(r.dir)
	said := func(content string) string {
		t.Helper()
		testkit.WriteFile(t, "cfg.txt", content)
		r.git("add", "cfg.txt")
		var out strings.Builder
		if code := RunHook(context.Background(), []string{"pre-commit", "main"}, &out); code != refusedExit {
			t.Fatalf("exit %d, said %q", code, out.String())
		}
		return out.String()
	}
	if got := said(marked()); !strings.Contains(got, "rewriting") || !strings.Contains(got, "commit --no-verify") {
		t.Errorf("a marked line: %q", got)
	}
	if got := said(genericLine()); strings.Contains(got, "commit --no-verify") {
		t.Errorf("a plain value: %q", got)
	}
}
