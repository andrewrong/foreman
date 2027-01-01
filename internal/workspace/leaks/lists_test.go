package leaks

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/privguard"
)

// wide is s as UTF-16 little endian, without a byte order mark.
func wide(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		b.WriteByte(c)
		b.WriteByte(0)
	}
	return b.String()
}

func bigEndian(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		b.WriteByte(0)
		b.WriteByte(c)
	}
	return b.String()
}

// test:leaks-unusable-word-lists (D-714): a list privguard would crash on, or
// read as words that match nothing, is refused by file and line, never by text.
func TestLeaksUnusableWordLists(t *testing.T) {
	t.Parallel()
	const w = fakeWord
	for name, c := range map[string]struct {
		body string
		want string // "line kind" of every problem
	}{
		"utf16 with a BOM":     {"\xff\xfe" + wide(w+"\n"), "1 byte order mark,1 bytes that are no UTF-8,1 NUL byte,2 NUL byte"},
		"utf16 without a BOM":  {wide(w + "\n"), "1 NUL byte,2 NUL byte"},
		"a byte of no UTF-8":   {"ok\n" + w + "\xc3\n", "2 bytes that are no UTF-8"},
		"CR line ends":         {w + "\rother\r", "1 carriage return without line feed"},
		"comment then CR":      {"# c\r" + w + "\r", "1 carriage return without line feed"},
		"bad word, comment":    {`"` + w + "\" # x\n" + w + ", # x\n\u200b # x\n", "1 quoted word,2 comma after the word,3 no visible character"},
		"BOM on a later line":  {"# c\n\ufeff" + w + "\n", "2 byte order mark"},
		"only invisible marks": {"\u200b\u200b\n", "1 no visible character"},
		"slash comment":        {"ok\n" + w + " // my host\n", "2 comment after the word"},
		"quoted":               {`"` + w + "\"\n'" + w + "'\n\u201c" + w + "\u201d\n", "1 quoted word,2 quoted word,3 quoted word"},
		"trailing comma":       {w + ",\n" + w + "\uff0c\n", "1 comma after the word,2 comma after the word"},
		"invalid in a comment": {w + " # caf\xe9\n", "1 bytes that are no UTF-8"},
		"list bullet":          {"- " + w + "\n*\t" + w + "\n", "1 list bullet before the word,2 list bullet before the word"},
		"zero width inside":    {w[:4] + "\u200b" + w[4:] + "\n" + w[:4] + "\u00ad" + w[4:] + "\n", "1 invisible character in the word,2 invisible character in the word"},
		"odd separator":        {w + "\u2028x\n" + w + "\fx\n", "1 control character or line separator in the word,2 control character or line separator in the word"},
		"usable":               {"# a comment # twice\r\n  C#\r\na#b\n#x\n" + w + " # my host, \"old\" // x\n" + w + "\t#x\r\n" + w + "\u3000#x#y\ntwo words\n1,234,567\n\u4e2d\u6587\u8bcd\n\t\n", ""},
	} {
		var got []string
		problems, err := ListProblems(wordList(t, c.body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, p := range problems {
			got = append(got, fmt.Sprintf("%d %s", p.Line, p.Kind))
		}
		if s := strings.Join(got, ","); s != c.want {
			t.Errorf("%s: problems %q, want %q", name, s, c.want)
		}
		if c.want == "" {
			continue
		}
		good, bad := wordList(t, "other\n"), wordList(t, c.body)
		for file, gate := range map[string]privguard.PushGate{
			"config/sensitive-terms.txt":  {TermsPath: bad},
			"config/projects/p.terms.txt": {TermsPath: good, ProjectTermsPath: bad},
		} {
			err := CheckLists(gate, "p")
			line, _, _ := strings.Cut(c.want, " ")
			if err == nil || !strings.Contains(err.Error(), file+" ") || !strings.Contains(err.Error(), "line "+line) ||
				strings.Contains(err.Error(), w) || strings.Contains(err.Error(), filepath.Dir(bad)) {
				t.Errorf("%s: %s: %v", name, file, err)
			}
		}
		if _, err := LoadTerms(good, bad); err == nil || strings.Contains(err.Error(), w) {
			t.Errorf("%s: loaded, or the error quotes the list: %v", name, err)
		}
	}
	gone := filepath.Join(t.TempDir(), "gone.txt")
	if got, err := LoadTerms(wordList(t, "C#\na#b\n"+w+" # x\n"), gone, ""); err != nil || strings.Join(got, ",") != "C#,a#b,"+w {
		t.Errorf("loaded %q, %v", got, err)
	}
}

// test:leaks-suspicious-word-lines-warn (D-718, D-723): a line that may be a word but
// probably matches less than its author thinks is named and holds nothing.
func TestLeaksSuspiciousWordLinesWarn(t *testing.T) {
	t.Parallel()
	list := wordList(t, "C#\n"+fakeWord+"#note\n\uff21\uff22\uff23\n"+fakeWord+" ; note\ncafe\u0301\n\u0645\u06cc\u200c\u062e\n"+
		"\u67d0\u67d0\uff08\u5317\u4eac\uff09\u516c\u53f8\nAcme, Inc.\nhttps://host/x\nwell-known\n# a#b\n")
	got, err := ListWarnings(list)
	if err != nil {
		t.Fatal(err)
	}
	want := "[{2 # inside the word, not a comment} {3 full-width letter or digit} {4 ; inside the word, not a comment} {5 combining accent} {6 invisible character in the word}]"
	if s := fmt.Sprint(got); s != want {
		t.Errorf("warnings %s, want %s", s, want)
	}
	if err := CheckLists(privguard.PushGate{TermsPath: list}, "p"); err != nil {
		t.Errorf("a warning held the project: %v", err)
	}
	if got, err := ListWarnings(wordList(t, fakeWord+"#x,\n")); err != nil || len(got) != 0 {
		t.Errorf("a problem line is warned about too: %v, %v", got, err)
	}
}

// test:leaks-privguard-panic-is-an-error (D-714): a panic of the library is an
// error that drops the panic's value, which may quote a list.
func TestLeaksPrivguardPanicIsAnError(t *testing.T) {
	t.Parallel()
	err := Safely(func() error {
		panic(fakeWord)
	})
	if err == nil || strings.Contains(err.Error(), fakeWord) || !strings.Contains(err.Error(), "panic in the privguard library") {
		t.Fatalf("error %v", err)
	}
	want := errors.New("x")
	if got := Safely(func() error { return want }); got != want {
		t.Errorf("an ordinary error became %v", got)
	}
}

// test:leaks-asset-private-values (D-714): a file with a NUL byte is read for
// e-mail addresses, private addresses, home paths and UTF-16 text too.
func TestLeaksAssetPrivateValues(t *testing.T) {
	t.Parallel()
	gate := privguard.PushGate{TermsPath: wordList(t, fakeWord+"\n")}
	held := "\x00" + wide("held@"+"corp-fixture.io") + "\x00"
	r, base := newRepo(t, map[string]string{"held.png": held})
	r.commit(map[string]string{"real.png": noise(60000), "held.png": held + "more\x00"})
	if got := r.commits(gate, "HEAD", "^"+base); got != "" {
		t.Errorf("harmless binaries refused: %s", got)
	}
	start := r.git("rev-parse", "HEAD")
	r.commit(map[string]string{
		"a.png":  "\x00someone@" + "corp-fixture.io\x00",
		"b.ttf":  "\x00\x01at 10." + "20.30.40\x00",
		"c.mp3":  "ID3\x00/Us" + "ers/alice/music\x00",
		"d.png":  "\x00\x00" + wide(fakeToken()) + "\x00",
		"e.png":  "\x00\x00" + wide(fakeWord) + "\x00",
		"f.png":  "\x89PNG\x00\x00\x00" + wide("someone@"+"corp-fixture.io"), // odd offset
		"g.woff": "\x00\x00\x00" + bigEndian(fakeWord),
	})
	want := "a.png email\nb.ttf ipv4\nc.mp3 abs-path\nd.png github-pat\ne.png owner-literal\nf.png email\ng.woff owner-literal"
	if got := r.commits(gate, "HEAD", "^"+start); got != want {
		t.Errorf("found %q, want %q", got, want)
	}
	// The session hook holds no list, yet knows the fixed shapes.
	hook := "a.png email\nb.ttf ipv4\nc.mp3 abs-path\nd.png github-pat\nf.png email"
	if got := r.commits(privguard.PushGate{BuiltinOnly: true}, "HEAD", "^"+start); got != hook {
		t.Errorf("built-in only found %q", got)
	}
}

// test:leaks-asset-generic-keys (D-714): gitleaks reads the text of a file with
// a NUL byte, which its own history scan skips.
func TestLeaksAssetGenericKeys(t *testing.T) {
	t.Parallel()
	held := "\x00" + genericLine() + "\x00"
	r, base := newRepo(t, map[string]string{"held.png": held})
	r.commit(map[string]string{"real.png": noise(60000), "held.png": held + "more\x00"})
	if got := r.found(base, base); got != "" {
		t.Errorf("harmless binaries refused: %s", got)
	}
	start := r.git("rev-parse", "HEAD")
	added := r.commit(map[string]string{"logo.png": "MZ\x00" + genericLine() + "\x00", "w.png": "\x00" + wide(genericLine()) + "\x00"})
	r.commit(map[string]string{"logo.png": "\x00", "w.png": "\x00"})
	got := r.found(start, start)
	for _, name := range []string{"logo.png@" + added[:8], "w.png@" + added[:8]} {
		if !strings.Contains(got, name) || !strings.Contains(got, "generic-api-key") {
			t.Errorf("found %q, want %s", got, name)
		}
	}
}
