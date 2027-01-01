package main

import (
	"archive/zip"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// test:foreman-ignores-the-callers-zones (D-723): privguard lets the words of a
// time zone name pass, so a zone its caller made up must not exist for foreman;
// a command run by `foreman cpu` still has the caller's variables.
func TestForemanIgnoresTheCallersZones(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const zone = "Zorkmid/Borogove"
	// The smallest zone file: version 1, one local time type, UTC.
	data := "TZif" + strings.Repeat("\x00", 16+19) + "\x01" + "\x00\x00\x00\x04" + strings.Repeat("\x00", 6) + "UTC\x00"
	zones, goroot := t.TempDir(), t.TempDir()
	testkit.WriteFile(t, filepath.Join(zones, zone), data)
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	w, err := z.CreateHeader(&zip.FileHeader{Name: zone, Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, filepath.Join(goroot, "lib", "time", "zoneinfo.zip"), archive.String())

	home := keeperHome(t, "")
	writeConfig(t, home, map[string]string{"sensitive-terms.txt": "zorkmid\n"})
	repo := testkit.NewRepo(t, map[string]string{"a.txt": "zone " + zone + "\n"})
	foreman := func(env string, args ...string) string {
		cmd := exec.Command(self, args...)
		cmd.Env = append(os.Environ(), "FOREMAN_TEST_RUN=1", "FOREMAN_HOME="+home, env)
		out, _ := cmd.CombinedOutput() // the exit code of a refused scan is not 0
		return string(out)
	}
	for _, env := range []string{"ZONEINFO=" + zones, "GOROOT=" + goroot} {
		if out := foreman(env, "privguard", "scan", repo); !strings.Contains(out, "禁止首次发布") || !strings.Contains(out, "a.txt") {
			t.Errorf("%s: a word passed as part of a zone: %q", env, out)
		}
		if out := foreman(env, "cpu", "--weight", "light", "--", "/usr/bin/env"); !strings.Contains(out, env+"\n") {
			t.Errorf("%s is missing from a command of foreman cpu:\n%s", env, out)
		}
	}
}
