package integrate

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

func TestFilesReadInOneBatch(t *testing.T) {
	t.Parallel()
	h := newHistDir(t)
	root, head := awkwardHistory(t, h)
	ctx := context.Background()
	want := map[FileRef]File{
		{head, "keep.txt"}:             {"k\n", true},
		{head, "empty.txt"}:            {"", true},
		{head, "bin.dat"}:              {"\x00\x01\x02\xff\n\x00", true},
		{head, "中文 é.txt"}:             {"4", true},
		{head, `q"uote's.txt`}:         {"3", true},
		{head, " lead and trail "}:     {"7", true},
		{head, ":(glob)*"}:             {"6", true},
		{head, "-dash"}:                {"5", true},
		{head, "renamed\tname.txt"}:    {"same content\nline\n", true},
		{head + "^", "with space.txt"}: {"1", true},
		{head, "with space.txt"}:       {},
		{head, "old name.txt"}:         {},
		{root, "old name.txt"}:         {"same content\nline\n", true},
		{head, "no such"}:              {},
		{head, "sub"}:                  {}, // a gitlink is not a file
	}
	var refs []FileRef
	for r := range want {
		refs = append(refs, r)
	}
	h.starts.Store(0)
	got, err := h.FilesRead(ctx, refs)
	mustErr(t, err)
	for i, r := range refs {
		if got[i] != want[r] {
			t.Errorf("%q: got %q %v, want %q %v", r.Path, got[i].Content, got[i].OK, want[r].Content, want[r].OK)
		}
	}
	// one batch, plus one tree lookup to confirm each of the four absences
	if n := h.starts.Load(); n > 5 {
		t.Errorf("%d git processes for %d files", n, len(refs))
	}
	h.starts.Store(0)
	if body, ok, err := h.FileAt(ctx, head, "keep.txt"); err != nil || !ok || body != "k\n" || h.starts.Load() != 1 {
		t.Errorf("FileAt: %q %v %v after %d processes, want one", body, ok, err, h.starts.Load())
	}
	// a name with a newline cannot go on a batch line
	for rev, want := range map[string]File{head: {"2", true}, root: {}} {
		body, ok, err := h.FileAt(ctx, rev, "new\nline.txt")
		if err != nil || (File{body, ok}) != want {
			t.Errorf("newline name at %s: %q %v %v", rev, body, ok, err)
		}
	}
	if got, err := h.FilesRead(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("no files: %v %v", got, err)
	}
}

// Absent, empty and failed are three answers.
func TestFilesReadFailureIsNotAbsence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHistDir(t)
	head := h.commit(t, "root", map[string]string{"a": "one", "b": "two"})
	for _, path := range []string{"a", "new\nline"} {
		if _, _, err := h.FileAt(ctx, strings.Repeat("1", 40), path); err == nil {
			t.Errorf("%q at a missing commit: no error", path)
		}
	}
	looseObject(t, h.Path, head+":b")
	if got, err := h.FilesRead(ctx, []FileRef{{head, "a"}, {head, "b"}}); err == nil {
		t.Errorf("missing blob: no error, got %+v", got)
	}
	for name, res := range map[string]git.Result{
		"exit":        {ExitCode: 128},
		"no output":   {},
		"cut content": {Stdout: []byte(strings.Repeat("a", 40) + " blob 9\nabc")},
		"odd answer":  {Stdout: []byte(head + ":a ambiguous\n")},
		"extra":       {Stdout: []byte(strings.Repeat("a", 40) + " blob 1\nx\nmore")},
	} {
		h.fake = func(git.Command) (git.Result, bool) { return res, true }
		if body, ok, err := h.FileAt(ctx, head, "a"); err == nil {
			t.Errorf("%s: no error, got %q %v", name, body, ok)
		}
	}
	h.fake = nil
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := h.FileAt(cancelled, head, "a"); err == nil {
		t.Error("cancelled context: no error")
	}
}
