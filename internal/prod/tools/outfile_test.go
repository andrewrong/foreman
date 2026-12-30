package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D-448: the CLI side of --out writes the whole body (0600, replacing an
// existing regular file, relative paths against the cwd) and returns only a
// summary.
func TestProdOutWritesFile(t *testing.T) {
	body := strings.Repeat("{\"k\":1}\n", 200000) + "END\n"
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("page.json", []byte(strings.Repeat("old", 3<<20)), 0o644); err != nil {
		t.Fatal(err)
	}
	abs, err := CheckOutPath("page.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := WriteOut(abs, FormatFileReply(FileReply{Status: 200, ContentType: "application/json", Body: []byte(body)}))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(abs)
	if err != nil || string(data) != body {
		t.Fatalf("file has %d bytes, want %d: %v", len(data), len(body), err)
	}
	if fi, _ := os.Stat(abs); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	for _, want := range []string{"HTTP 200", "application/json", "bytes: 1600004", "truncated: no", abs} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "END") || strings.Contains(s, "\"k\"") || len(s) > 400 {
		t.Errorf("summary carries the body (%d bytes)", len(s))
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".foreman-out-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

// D-448: a body cut at the 16 MiB cap is flagged in the summary.
func TestProdOutSaysTruncated(t *testing.T) {
	t.Parallel()
	abs := filepath.Join(t.TempDir(), "o.txt")
	s, err := WriteOut(abs, FormatFileReply(FileReply{Status: 200, ContentType: "text/plain", Truncated: true, Body: []byte("abc")}))
	if err != nil || !strings.Contains(s, "truncated: yes") || !strings.Contains(s, "16 MiB") {
		t.Errorf("summary %q, %v", s, err)
	}
}

// D-448: only a regular file is created or overwritten; a directory or a
// symlink is refused and the link's target is left alone.
func TestProdOutRefusesLinkAndDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, link} {
		if _, err := CheckOutPath(p); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Errorf("symlink target changed: %q", b)
	}
	if _, err := CheckOutPath(filepath.Join(dir, "new")); err != nil {
		t.Errorf("new file refused: %v", err)
	}
}
