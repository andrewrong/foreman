package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D-660: privacy_review is off by default (no program), runs at 09:30, and
// wants absolute paths and a HH:MM time.
// test:privacy-review-config
func TestPrivacyReviewConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	e, err := Load(home)
	if err != nil || e.Runtime.PrivacyReview != (PrivacyReview{At: "09:30"}) {
		t.Fatalf("defaults: %+v, %v", e.Runtime.PrivacyReview, err)
	}
	p := filepath.Join(home, Dir, RuntimeFile)
	b, _ := os.ReadFile(p)
	write := func(body string) {
		if err := os.WriteFile(p, []byte(string(b)+"[privacy_review]\n"+body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("program = \"/opt/bin/privguard\"\nhome = \"/srv/pg\"\nat = \"21:05\"")
	e, err = Load(home)
	if want := (PrivacyReview{Program: "/opt/bin/privguard", Home: "/srv/pg", At: "21:05"}); err != nil || e.Runtime.PrivacyReview != want {
		t.Fatalf("from the file: %+v, %v", e.Runtime.PrivacyReview, err)
	}
	for _, bad := range []string{"program = \"rel/privguard\"\nhome = \"/srv/pg\"", "program = \"/p\"", "program = \"/p\"\nhome = \"rel\"", "at = \"9am\"", "at = \"24:00\""} {
		write(bad)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "privacy_review") {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}
