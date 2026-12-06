package schema

import "testing"

// D-305: [draft] carries the wiring and input module prefixes; absent means
// both lists are empty (the draft wiring rule is off).
func TestProjectDraftWiringKeysLoad(t *testing.T) {
	const base = "repo_path = \"/srv/p\"\ngithub_repo = \"acme/p\"\ndefault_branch = \"main\"\n"
	e := Defaults()
	if err := applyFile(e, "projects/p.toml", []byte(base+"[draft]\nwiring_modules = [\"cmd/ot\"]\ninput_modules = [\"internal/pages\"]\n")); err != nil {
		t.Fatal(err)
	}
	d := e.Projects["p"].Draft
	if len(d.WiringModules) != 1 || d.WiringModules[0] != "cmd/ot" || len(d.InputModules) != 1 || d.InputModules[0] != "internal/pages" {
		t.Fatalf("draft = %+v", d)
	}
	e = Defaults()
	if err := applyFile(e, "projects/p.toml", []byte(base)); err != nil {
		t.Fatal(err)
	}
	if d := e.Projects["p"].Draft; len(d.WiringModules) != 0 || len(d.InputModules) != 0 {
		t.Fatalf("absent config must leave the rule off: %+v", d)
	}
}
