package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// test:status-shows-window-tmp (D-736): `foreman status` prints each window's
// use of its TMPDIR and what the last pass did there.
func TestStatusShowsWindowTmp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREMAN_HOME", home)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, shorttmp.WindowName(home, "demo"), "stale")
	for _, d := range []string{filepath.Join(home, "windows", "demo"), dir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	now, ok := shorttmp.FSNow(root)
	if !ok {
		t.Fatal("no file system time")
	}
	now = now.Add(100 * time.Hour)
	shorttmp.WindowTmp{Root: root, Home: home, Now: now,
		Open: func() (map[uint64]bool, error) { return map[uint64]bool{}, nil }}.Due(now)

	var out, errb bytes.Buffer
	if code := run([]string{"status"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	for _, want := range []string{"需求窗口临时目录（", "仅记录，未删除", "demo：占用 2 MiB；平时会删 1 项（2 MiB），紧张时另删 0 项（0 MiB）：stale（2 MiB，100 小时未动）"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
}
