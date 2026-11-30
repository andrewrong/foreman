package schema

import (
	"strings"
	"testing"
)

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
	lines := CIGaps(map[string]Project{"demo": p}, realProfiles(t))
	if len(lines) != 1 {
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

	// A project that declares no CI checks, and a fully covered one, say nothing.
	none := loadCI(t, "")
	full := loadCI(t, "[[ci]]\nname = \"a\"\nwaive = \"network\"\n")
	if got := CIGaps(map[string]Project{"a": none, "b": full}, realProfiles(t)); len(got) != 0 {
		t.Errorf("lines %q", got)
	}
}

// same_as also matches the language profile's own commands, and a project
// override of the language replaces them.
func TestCiSameAsFollowsProfileOverride(t *testing.T) {
	t.Parallel()
	tsc := `same_as = ["{pm}", "exec", "tsc", "--noEmit"]`
	p := loadCI(t, "[[ci]]\nname = \"tsc\"\n"+tsc+"\n")
	if got := CIGaps(map[string]Project{"demo": p}, realProfiles(t)); len(got) != 0 {
		t.Errorf("profile command not matched: %q", got)
	}
	p = loadCI(t, "[profile.typescript]\nl0 = []\nfull = []\n\n[[ci]]\nname = \"tsc\"\n"+tsc+"\n")
	if got := CIGaps(map[string]Project{"demo": p}, realProfiles(t)); len(got) != 1 {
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
