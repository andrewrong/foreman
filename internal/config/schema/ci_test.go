package schema

import (
	"strings"
	"testing"
	"time"
)

func ciNow() time.Time { return time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC) }

// test:ci-waive-expiry (D-192): a waive may carry an expiry; an expired one or
// one more than 30 days ahead is a gap again, one without an expiry keeps
// working and is listed as no-expiry; a project without [[ci]] is "not enabled".
func TestCiWaiveExpiry(t *testing.T) {
	t.Parallel()
	row := func(until string) string {
		s := "[[ci]]\nname = \"x\"\nwaive = \"needs docker\"\n"
		if until != "" {
			s += "waive_until = \"" + until + "\"\n"
		}
		return s
	}
	for until, wantGap := range map[string]bool{"2026-12-02": false, "2027-01-01": false, "2027-01-02": true, "2026-12-01": true} {
		got := CIGaps(map[string]Project{"demo": loadCI(t, row(until))}, realProfiles(t), ciNow())
		if (len(got) > 0) != wantGap {
			t.Errorf("until %s: lines %q", until, got)
		}
	}
	got := CIGaps(map[string]Project{"demo": loadCI(t, row(""))}, realProfiles(t), ciNow())
	if len(got) != 1 || !strings.Contains(got[0], "no-expiry") {
		t.Errorf("no-expiry waive: %q", got)
	}
	got = CIGaps(map[string]Project{"demo": loadCI(t, "")}, realProfiles(t), ciNow())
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
	lines := CIGaps(map[string]Project{"demo": p}, realProfiles(t), ciNow())
	if len(lines) != 2 || !strings.Contains(lines[1], "no-expiry") { // the test-pg waive has no expiry (D-192)
		t.Fatalf("lines %q", lines)
	}
	l := lines[0]
	for _, want := range []string{"项目 demo", "L0 未覆盖", "golangci-lint", "go vet with other flags"} {
		if !strings.Contains(l, want) {
			t.Errorf("line lacks %q: %s", want, l)
		}
	}
	for _, covered := range []string{"go test", "size ratchet", "test-pg"} {
		if strings.Contains(l, "、"+covered) || strings.Contains(l, "："+covered) {
			t.Errorf("%q reported as uncovered: %s", covered, l)
		}
	}

	// A fully covered project says nothing (its waive has no expiry: only the
	// no-expiry note).
	full := loadCI(t, "[[ci]]\nname = \"a\"\nwaive = \"network\"\nwaive_until = \"2026-12-20\"\n")
	if got := CIGaps(map[string]Project{"b": full}, realProfiles(t), ciNow()); len(got) != 0 {
		t.Errorf("lines %q", got)
	}
}

// same_as also matches the language profile's own commands, and a project
// override of the language replaces them.
func TestCiSameAsFollowsProfileOverride(t *testing.T) {
	t.Parallel()
	tsc := `same_as = ["{pm}", "exec", "tsc", "--noEmit"]`
	p := loadCI(t, "[[ci]]\nname = \"tsc\"\n"+tsc+"\n")
	if got := CIGaps(map[string]Project{"demo": p}, realProfiles(t), ciNow()); len(got) != 0 {
		t.Errorf("profile command not matched: %q", got)
	}
	p = loadCI(t, "[profile.typescript]\nl0 = []\nfull = []\n\n[[ci]]\nname = \"tsc\"\n"+tsc+"\n")
	if got := CIGaps(map[string]Project{"demo": p}, realProfiles(t), ciNow()); len(got) != 1 {
		t.Errorf("switched-off command still matched: %q", got)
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
