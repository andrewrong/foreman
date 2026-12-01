package schema

import (
	"strings"
	"testing"
	"time"
)

func ciNow() time.Time { return time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC) }

// test:ci-waive-expiry (D-192): a waive may carry an expiry that is honoured
// (today still holds, yesterday is a gap again, any distance ahead is fine); one
// without an expiry holds until removed and is never nagged about; a project
// without [[ci]] is "not enabled".
func TestCiWaiveExpiry(t *testing.T) {
	t.Parallel()
	row := func(until string) string {
		s := "[[ci]]\nname = \"x\"\nwaive = \"needs docker\"\n"
		if until != "" {
			s += "waive_until = \"" + until + "\"\n"
		}
		return s
	}
	for until, covered := range map[string]bool{"2026-12-02": true, "2027-01-01": true, "2028-06-01": true, "2026-12-01": false, "": true} {
		p := loadCI(t, row(until))
		if got := RowCovered(p.CI[0], L0Set(p, realProfiles(t)), ciNow()); got != covered {
			t.Errorf("until %q: covered %v", until, got)
		}
		if lines := CIGaps(map[string]Project{"demo": p}); len(lines) != 0 {
			t.Errorf("until %q: status lines %q (a waive never shows up in status)", until, lines)
		}
	}
	got := CIGaps(map[string]Project{"demo": loadCI(t, "")})
	if len(got) != 1 || !strings.Contains(got[0], "未启用") {
		t.Errorf("no [[ci]]: %q", got)
	}
	for name, body := range map[string]string{
		"until without waive": "[[ci]]\nname = \"a\"\nl0 = [\"true\"]\nwaive_until = \"2026-12-31\"\n",
		"bad date":            "[[ci]]\nname = \"a\"\nwaive = \"x\"\nwaive_until = \"soon\"\n",
		"step without job":    "[[ci]]\nname = \"a\"\nwaive = \"x\"\nstep = \"s\"\n",
		"job without file":    "[[ci]]\nname = \"a\"\nwaive = \"x\"\njob = \"j\"\n",
	} {
		home := t.TempDir()
		writeOwner(t, home, nil)
		write(t, home, "projects/demo.toml", ciProjectBase+body)
		if _, err := Load(home); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

const ciProjectBase = "repo_path = \"/work/demo\"\ngithub_repo = \"someone/demo\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"vet\", \"{affected_go_packages}\"], [\"go\", \"test\", \"{affected_go_packages}\"]]\n"

func loadCI(t *testing.T, body string) Project {
	t.Helper()
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/demo.toml", ciProjectBase+body)
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	return e.Projects["demo"]
}

// test:l0-covers-l1 (D-046, D-055, D-167): a CI check the project declares and
// L0 neither runs, mirrors nor waives is reported in Chinese by name; the
// covered ones are not.
func TestL0CoversL1(t *testing.T) {
	t.Parallel()
	p := loadCI(t, `
[[ci]]
name = "go test"
same_as = ["go", "test", "{affected_go_packages}"]

[[ci]]
name = "size ratchet"
l0 = ["go", "run", "./scripts/ratchet", "--base", "{base_sha}"]

[[ci]]
name = "test-pg"
waive = "needs docker"

[[ci]]
name = "golangci-lint"

[[ci]]
name = "go vet with other flags"
same_as = ["go", "vet", "-vettool=x", "./..."]
`)
	have := L0Set(p, realProfiles(t))
	got := map[string]bool{}
	for _, c := range p.CI {
		got[c.Name] = RowCovered(c, have, ciNow())
	}
	want := map[string]bool{"go test": true, "size ratchet": true, "test-pg": true, "golangci-lint": false, "go vet with other flags": false}
	for n, w := range want {
		if got[n] != w {
			t.Errorf("%q covered = %v, want %v", n, got[n], w)
		}
	}
	// Uncovered rows are OB-19's to list, not the status line's: no duplicate.
	if lines := CIGaps(map[string]Project{"demo": p}); len(lines) != 0 {
		t.Errorf("status lines %q", lines)
	}
}

// same_as also matches the language profile's own commands, and a project
// override of the language replaces them.
func TestCiSameAsFollowsProfileOverride(t *testing.T) {
	t.Parallel()
	tsc := `same_as = ["{pm}", "exec", "tsc", "--noEmit"]`
	p := loadCI(t, "[[ci]]\nname = \"tsc\"\n"+tsc+"\n")
	if !RowCovered(p.CI[0], L0Set(p, realProfiles(t)), ciNow()) {
		t.Errorf("profile command not matched")
	}
	p = loadCI(t, "[profile.typescript]\nl0 = []\nfull = []\n\n[[ci]]\nname = \"tsc\"\n"+tsc+"\n")
	if RowCovered(p.CI[0], L0Set(p, realProfiles(t)), ciNow()) {
		t.Errorf("switched-off command still matched")
	}
}

// The [[ci]] l0 commands become the project-wide override; a malformed entry
// is refused at load.
func TestCiChecksValidateAndFoldIntoOverrides(t *testing.T) {
	t.Parallel()
	p := loadCI(t, "[[ci]]\nname = \"a\"\nl0 = [\"sh\", \"-c\", \"true\"]\n\n[[ci]]\nname = \"b\"\nl0 = [\"true\"]\n")
	o := ProfileOverrides(p)
	if w := o["*"].L0; w == nil || len(*w) != 2 || (*w)[1][0] != "true" {
		t.Errorf("project-wide override %+v", o["*"])
	}
	for name, body := range map[string]string{
		"no name":        "[[ci]]\nwaive = \"x\"\n",
		"duplicate name": "[[ci]]\nname = \"a\"\nwaive = \"x\"\n[[ci]]\nname = \"a\"\nwaive = \"y\"\n",
		"two modes":      "[[ci]]\nname = \"a\"\nwaive = \"x\"\nl0 = [\"true\"]\n",
		"empty program":  "[[ci]]\nname = \"a\"\nl0 = [\"\"]\n",
		"unknown key":    "[[ci]]\nname = \"a\"\nrun = [\"true\"]\n",
	} {
		home := t.TempDir()
		writeOwner(t, home, nil)
		write(t, home, "projects/demo.toml", ciProjectBase+body)
		if _, err := Load(home); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
