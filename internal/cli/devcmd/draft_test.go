package devcmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:draft-cli-passes-home-and-args (D-469): `foreman draft` parses the
// command line, takes the home from FOREMAN_HOME and hands both to the draft
// package; the judgement itself is tested there.
func TestDraftCliPassesHomeAndArgs(t *testing.T) {
	example := filepath.Join("..", "..", "..", "skills", "foreman-submit", "example-draft.json")
	raw, err := os.ReadFile(example)
	if err != nil {
		t.Fatal(err)
	}
	do := func(args ...string) (int, string) {
		var out, errb bytes.Buffer
		code := run(append([]string{"draft"}, args...), &out, &errb)
		return code, out.String() + errb.String()
	}

	t.Setenv("FOREMAN_HOME", "")
	if code, out := do("submit"); code != 2 || !strings.Contains(out, "draft submit <file>") {
		t.Errorf("usage: code %d, %q", code, out)
	}
	if code, out := do("check", filepath.Join(t.TempDir(), "missing.json")); code != 2 || !strings.Contains(out, "foreman draft check") {
		t.Errorf("unreadable file: code %d, %q", code, out)
	}
	if code, out := do("submit", example); code != 1 || !strings.Contains(out, "FOREMAN_HOME is not set") {
		t.Errorf("no home: code %d, %q", code, out)
	}

	home := t.TempDir()
	t.Setenv("FOREMAN_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config", "sensitive-terms.txt"), []byte("# no words\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := do("submit", example)
	if code != 0 || !strings.Contains(out, "delivered to") {
		t.Fatalf("submit with a home: code %d, %q", code, out)
	}
	delivered, err := filepath.Glob(filepath.Join(home, "inbox", "*.json"))
	if err != nil || len(delivered) != 1 {
		t.Fatalf("inbox holds %v (%v)", delivered, err)
	}
	if got, err := os.ReadFile(delivered[0]); err != nil || !bytes.Equal(got, raw) {
		t.Errorf("the inbox file is not the submitted draft (%v)", err)
	}
}
