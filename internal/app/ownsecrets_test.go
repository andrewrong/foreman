package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/privguard"
)

// test:app-own-secrets-reach-privacy-checks (D-287): the secret values the
// operator configured reach the owner-text check as built by the app, so an
// outbound message that holds one is masked whatever its shape, and advisory
// findings reach the app log. The values are fakes of no known format.
func TestAppOwnSecretsReachPrivacyChecks(t *testing.T) {
	t.Parallel()
	gh, model := "fake-pat-9dk2-lm3q-xz81", "fake-model-key-7rt4-bn55"
	cfg := Config{GitHubToken: gh, ModelToken: model}
	own := cfg.OwnSecrets()
	if len(own) != 2 {
		t.Fatalf("own secrets = %d values, want 2", len(own))
	}
	if got := (Config{}).OwnSecrets(); len(got) != 0 {
		t.Errorf("empty config yields %d own secrets", len(got))
	}

	checked, n, err := privguard.CheckText(notifywire.TextChecker(own...), "ok line\nleak "+gh+"\nmodel "+model+"\n")
	if err != nil {
		t.Fatal(err)
	}
	out := checked.String()
	if n != 2 || strings.Contains(out, gh) || strings.Contains(out, model) || !strings.Contains(out, "ok line") {
		t.Errorf("owner text keeps an own secret or drops a clean line (%d lines replaced):\n%s", n, out)
	}

	var logged []string
	cfg.Logf = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	advisoryLogf(cfg)("advice text")
	if len(logged) != 1 || logged[0] != "advice text" {
		t.Errorf("advisory log = %q", logged)
	}
	advisoryLogf(Config{})("no logger set") // must not panic
}
