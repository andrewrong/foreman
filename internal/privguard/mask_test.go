package privguard

import (
	"reflect"
	"strings"
	"testing"
)

// The production broker masks only secrets inside a line (D-335, PR-12): an
// email, an address or a path in the same line stay, a secret becomes
// [REDACTED:<rule>], and the rules hit are reported without values.
func TestMaskerMasksOnlySecrets(t *testing.T) {
	pat := fakeCreds()["github-pat"]
	own := "own-secret-value-" + "42"
	m, err := NewMasker([]string{own})
	if err != nil {
		t.Fatal(err)
	}
	line := "user a@example.com from 10.1.2." + "3 at /srv/x token " + pat + " own " + own + " end"
	out, kinds := m.Mask(line)
	if strings.Contains(out, pat) || strings.Contains(out, own) {
		t.Fatalf("secret left in %q", out)
	}
	for _, keep := range []string{"a@example.com", "10.1.2." + "3", "/srv/x", " end"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q was masked in %q", keep, out)
		}
	}
	if !strings.Contains(out, "[REDACTED:github-pat]") || !strings.Contains(out, "[REDACTED:own-secret]") {
		t.Errorf("placeholders missing in %q", out)
	}
	if want := []string{"github-pat", "own-secret"}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds = %v, want %v", kinds, want)
	}
	plain, kinds := m.Mask("nothing secret, mail a@example.com\nsecond 10.0.0." + "1")
	if plain != "nothing secret, mail a@example.com\nsecond 10.0.0."+"1" || len(kinds) != 0 {
		t.Errorf("plain text changed: %q %v", plain, kinds)
	}
	url, kinds := m.Mask("dsn postgres://app:" + "hunter2pw@db" + ".corp.io/db ok")
	if strings.Contains(url, "hunter2pw") || len(kinds) != 1 {
		t.Errorf("url credentials: %q %v", url, kinds)
	}
}
