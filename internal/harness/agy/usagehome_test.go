package agy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The usage poll runs outside any sandbox: the windows' dedicated home must not
// reach it, or the CLI looks for a keychain there and the owner gets a dialog.
// test:agy-usage-keeps-own-home (D-711)
func TestAgyUsageKeepsOwnHome(t *testing.T) {
	t.Setenv("HOME", "/srv/example/own-home")
	for name, home := range map[string]string{"with agy_home": "/srv/example/agy-home", "without": ""} {
		rec := filepath.Join(t.TempDir(), "rec")
		bin := fake(t, `echo "$HOME" >> "`+rec+`"
echo '{}'
`)
		_, _ = Consult{Command: bin, Home: home}.Usage(context.Background())
		raw, err := os.ReadFile(rec)
		if err != nil {
			t.Fatalf("%s: the CLI was not run: %v", name, err)
		}
		for _, got := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if got != "/srv/example/own-home" {
				t.Errorf("%s: the child's HOME is %q", name, got)
			}
		}
	}
}
