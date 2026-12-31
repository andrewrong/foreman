package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A confined program reads nothing but the system, itself, its home and its
// scratch directory, writes only the last two, and gets an environment of its
// own; a home that holds the owner's or foreman's home is refused.
// test:confined-reads-only-home-and-scratch (D-711)
func TestConfinedReadsOnlyHomeAndScratch(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for _, d := range []string{"owner/agy-home", "owner/bin", "scratch", "foreman"} {
		os.MkdirAll(filepath.Join(root, d), 0o700)
	}
	prog := filepath.Join(root, "owner/bin/agy")
	os.WriteFile(prog, nil, 0o755)
	t.Setenv("CANARY_TOKEN", "leak")
	c := Confined{Program: prog, Home: filepath.Join(root, "owner/agy-home"), Scratch: filepath.Join(root, "scratch"),
		Hosts: []string{"*.googleapis.com"}, OwnerHome: filepath.Join(root, "owner"), ForemanHome: filepath.Join(root, "foreman")}
	raw, err := c.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var s srtSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	fs := s.Filesystem
	if !slices.Equal(fs.DenyRead, []string{"/"}) {
		t.Errorf("denyRead %v, want everything", fs.DenyRead)
	}
	for _, p := range fs.AllowRead {
		if strings.HasPrefix(p, root) && p != c.Home && p != c.Tmp() && p != prog {
			t.Errorf("allowRead %s", p)
		}
		// Of the directories at the top, only the system's own.
		if p == "/" || filepath.Dir(p) == "/" && !slices.Contains([]string{"/System", "/dev", "/etc"}, p) {
			t.Errorf("allowRead %s", p)
		}
	}
	for _, p := range []string{c.Home, c.Tmp(), prog} {
		if !slices.Contains(fs.AllowRead, p) {
			t.Errorf("allowRead lacks %s", p)
		}
	}
	for _, p := range fs.AllowWrite {
		if p != c.Home && p != c.Tmp() && p != "/dev/null" {
			t.Errorf("allowWrite %s", p)
		}
	}
	if !slices.Equal(s.Network.AllowedDomains, []string{"*.googleapis.com"}) || len(s.Network.AllowUnixSockets) != 0 {
		t.Errorf("network %+v", s.Network)
	}
	env := strings.Join(c.Env(), "\n")
	if !strings.Contains(env, "HOME="+c.Home) || !strings.Contains(env, "TMPDIR="+c.Tmp()) || strings.Contains(env, "CANARY") {
		t.Errorf("env %q", env)
	}
	for name, home := range map[string]string{"empty": "", "relative": "x", "owner home": c.OwnerHome, "above the owner home": root, "foreman home": c.ForemanHome} {
		bad := c
		bad.Home = home
		if _, err := bad.SettingsJSON(); err == nil {
			t.Errorf("%s accepted as the home", name)
		}
	}
}

// The dedicated home is a directory of its own: not the owner's or foreman's
// home, not above them, not under foreman's home or a place credentials live,
// also through a link.
// test:confined-login-home-is-its-own (D-711)
func TestConfinedLoginHomeIsItsOwn(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	owner, foreman, secrets := filepath.Join(root, "owner"), filepath.Join(root, "foreman"), filepath.Join(root, "secrets")
	bad := []string{owner, root, foreman, filepath.Join(foreman, "agy"), secrets, filepath.Join(secrets, "x"),
		filepath.Join(owner, ".ssh"), filepath.Join(owner, ".config/agy"), filepath.Join(owner, ".claude/x"), filepath.Join(owner, ".gemini"),
		filepath.Join(owner, ".aws"), filepath.Join(owner, ".gnupg"), filepath.Join(owner, "Library/Keychains")}
	good := []string{filepath.Join(owner, "agy-home"), filepath.Join(root, "elsewhere/agy-home"), filepath.Join(owner, ".sshx")}
	for _, d := range append(append([]string{}, bad...), good...) {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	os.Symlink(filepath.Join(owner, ".ssh"), link)
	for _, d := range append(bad, link, "", "x") {
		if err := DedicatedHome(d, owner, foreman, secrets, ""); err == nil {
			t.Errorf("%q accepted", d)
		}
	}
	for _, d := range good {
		if err := DedicatedHome(d, owner, foreman, secrets, ""); err != nil {
			t.Errorf("%q: %v", d, err)
		}
	}
}
