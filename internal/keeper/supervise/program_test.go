package supervise

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const sleeper = "#!/bin/sh\nexec sleep 3600\n"

// install atomically puts a program with body at path, last changed on the
// given December day (local time).
func install(t *testing.T, path, body string, day int) {
	t.Helper()
	when := time.Date(2026, time.December, day, 9, 0, 0, 0, time.Local)
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, when, when); err != nil {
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
	install(t, bin, sleeper, 10)
	link := filepath.Join(t.TempDir(), "ollama") // what a package manager puts on PATH
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	sp.Run = []string{link}
	sup, _, _ := newSup()
	t.Cleanup(func() { sup.Stop("ollama", 0) })
	if got := ProgramText(sp.Dir); got != "" {
		t.Fatalf("before any start: %q", got)
	}
	if err := sup.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	if got := ProgramText(sp.Dir); got != "；程序 12-10 更新" {
		t.Fatalf("after start: %q", got)
	}
	install(t, bin, sleeper+"# v2\n", 14)
	if got := ProgramText(sp.Dir); got != "；程序 12-10 更新；程序已更新，重启后生效" {
		t.Fatalf("after the program changed on disk: %q", got)
	}
	sup.Stop("ollama", 0)
	if err := sup.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	if got := ProgramText(sp.Dir); got != "；程序 12-14 更新" {
		t.Fatalf("after the restart: %q", got)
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
