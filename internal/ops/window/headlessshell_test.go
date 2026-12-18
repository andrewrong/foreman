package window

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const chromiumRendezvous = `org\.chromium\.Chromium\.MachPortRendezvousServer\.`

// test:window-profile-headless-shell (D-524)
func TestWindowProfileHeadlessShell(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configured bool
	}{{"configured", true}, {"unset", false}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			shellDir := filepath.Join(filepath.Dir(r.home), "shell")
			r.write(filepath.Join(shellDir, "chrome-headless-shell"), "#!/bin/sh\n")
			toml := runtimeTOML(filepath.Join(r.user, "secrets"))
			if tc.configured {
				toml = strings.Replace(toml, "[sandbox]\n", "[sandbox]\nheadless_shell = \""+filepath.Join(shellDir, "chrome-headless-shell")+"\"\n", 1)
			}
			r.write(filepath.Join(r.home, "config", "runtime.toml"), toml)
			r.write(filepath.Join(r.home, "windows", "config.toml"), "claude = \"claude\"\nsafehouse = [\"safehouse\"]\n")
			r.ok("add", "p0-req")
			r.ok("_exec", "p0-req")

			profile := r.read(r.prefixed("--append-profile="))
			ro := strings.Split(r.prefixed("--add-dirs-ro="), ":")
			for _, rule := range []string{"allow mach-register", "allow mach-lookup"} {
				has := false
				for _, line := range strings.Split(profile, "\n") {
					if strings.Contains(line, rule) && strings.Contains(line, chromiumRendezvous) {
						has = true
					}
				}
				if has != tc.configured {
					t.Errorf("%s rule present=%v want %v:\n%s", rule, has, tc.configured, profile)
				}
			}
			if got := slices.Contains(ro, shellDir); got != tc.configured {
				t.Errorf("read dirs contain shell dir=%v want %v: %q", got, tc.configured, ro)
			}
			if _, err := os.Stat(shellDir); err != nil {
				t.Fatal(err)
			}
		})
	}
}
