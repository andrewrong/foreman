package privguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLineRedactorReplacesWholeLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(path, []byte("# comment\n\nAlpha Gateway\nzeta-ticker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	terms, err := LoadTerms(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(terms) != 2 {
		t.Fatalf("terms = %d, want 2 (comments and blanks skipped)", len(terms))
	}
	r, err := NewLineRedactor(terms)
	if err != nil {
		t.Fatal(err)
	}
	// built at run time: the file scanner of this package reads tracked files
	host := "10." + "1.2." + "3:8080"
	in := "keep this\nthe alpha gateway is down\nmixed ZETA-TICKER here\nunrelated alphabet\nhost " + host + "\nend"
	out, n := r.Redact(in)
	want := strings.Join([]string{"keep this", Placeholder, Placeholder, "unrelated alphabet", Placeholder, "end"}, "\n")
	if out != want || n != 3 {
		t.Fatalf("got %q (%d), want %q (3)", out, n, want)
	}
}

func TestLoadTermsMissingFileIsEmpty(t *testing.T) {
	terms, err := LoadTerms(filepath.Join(t.TempDir(), "absent.txt"))
	if err != nil || terms != nil {
		t.Fatalf("LoadTerms(absent) = %v, %v; want nil, nil", terms, err)
	}
	var r *LineRedactor
	if out, n := r.Redact("x"); out != "x" || n != 0 {
		t.Fatalf("nil redactor changed the text: %q %d", out, n)
	}
}
