package schema

import "testing"

const demoProject = `
repo_path = "/work/demo"
github_repo = "someone/demo"
default_branch = "main"
l0 = [["go", "test", "./..."]]
`

// OB-6 (D-127 3): the outbound privacy gate has no switch. Any key that would
// turn it off is an unknown key, and unknown keys reject the whole config.
// The project's terms list lives beside the project files and is not one.
func TestProjectConfigHasNoKeyThatSwitchesTheGateOff(t *testing.T) {
	for _, key := range []string{"privacy_gate = false", "outbound_gate = \"off\"", "privguard = false", "[privguard]\nenabled = false"} {
		home := t.TempDir()
		writeOwner(t, home, nil)
		write(t, home, "projects/demo.toml", demoProject+key+"\n")
		if _, err := Load(home); err == nil {
			t.Errorf("config with %q was accepted", key)
		}
	}
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/demo.toml", demoProject)
	write(t, home, "projects/demo.terms.txt", "# only comments\n")
	if _, err := Load(home); err != nil {
		t.Fatalf("a project terms file next to the project file must not break Load: %v", err)
	}
}
