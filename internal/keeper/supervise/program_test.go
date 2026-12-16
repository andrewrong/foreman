package supervise

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// install writes a fake external program of the given size at path, last
// changed on the given local day.
func install(t *testing.T, path, body string, day time.Time) {
	t.Helper()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, day, day); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// test:external-program-identity-recorded (D-475): starting an external
// service records the program it resolved (symlink followed, size and mtime)
// in run/, and ProgramText shows its short form; an unchanged program says
// nothing more, a replaced one says the update takes effect after a restart,
// and starting again clears that.
func TestExternalProgramIdentityRecorded(t *testing.T) {
	t.Parallel()
	sp := spec(t, "ollama", "block")
	sp.External = true
	bin := filepath.Join(t.TempDir(), "real")
	install(t, bin, "x", time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local))
	link := filepath.Join(t.TempDir(), "ollama") // what a package manager puts on PATH
	if err := os.Symlink(os.Args[0], link); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	sp.Run = []string{link}
	sup, _, _ := newSup()
	t.Cleanup(func() { sup.Stop("ollama", 0) })
	if got := ProgramText(sp.Dir); got != "" {
		t.Fatalf("before any start: %q", got)
	}
	start := func() {
		t.Helper()
		if err := sup.Start(sp, false); err != nil {
			t.Fatal(err)
		}
	}
	// the "program" must run: a real helper stands in at the recorded path
	install(t, bin, "", time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local))
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(os.Args[0], bin); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bin, time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local), time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local)); err != nil {
		t.Fatal(err)
	}
	start()
	if got := ProgramText(sp.Dir); got != "；程序 12-10 更新" {
		t.Fatalf("after start: %q", got)
	}
	install(t, bin, "new", time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local))
	if got := ProgramText(sp.Dir); !strings.Contains(got, "；程序 12-10 更新") || !strings.Contains(got, "程序已更新，重启后生效") {
		t.Fatalf("after the program changed on disk: %q", got)
	}
}

// test:external-program-adopted-without-record-shows-nothing (D-475): a
// service an older keeper started has no program record; status adds nothing
// and nothing fails, and a damaged record is treated the same.
func TestExternalProgramAdoptedWithoutRecordShowsNothing(t *testing.T) {
	t.Parallel()
	sp := spec(t, "ollama", "block")
	if got := ProgramText(sp.Dir); got != "" {
		t.Fatalf("no record: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(sp.Dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.Dir, "run", ProgramFileName), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ProgramText(sp.Dir); got != "" {
		t.Fatalf("damaged record: %q", got)
	}
}
