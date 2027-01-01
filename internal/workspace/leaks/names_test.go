package leaks

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

// test:leaks-key-shaped-names-are-hidden (D-721): a file name part that holds a
// key of any usual shape is not shown, with what follows it.
func TestLeaksKeyShapedNamesAreHidden(t *testing.T) {
	t.Parallel()
	sc, err := textScanner(privguard.PushGate{BuiltinOnly: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := testkit.FakeSecret()
	hex := fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
	letters := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return 'g' + r - '0'
		}
		return r
	}, hex)
	for _, key := range []string{"dop_" + "v1_" + hex, "hf" + "_" + letters[:34], value, value[:20], hex[:32], hex, letters[:30],
		"secret-" + value, "secret_" + value[:16], "api_key/" + value, "token/" + hex[:20], testkit.FakeToken(),
		hex[:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:32]} {
		for _, form := range []string{"%s", "%s.txt", "conf/%s/deep.txt", "conf/a-%s-b.env"} {
			name := fmt.Sprintf(form, key)
			got := maskName(sc, name)
			if !strings.Contains(got, hiddenName) || strings.Contains(got, key[len(key)-8:]) || strings.HasPrefix(name, "conf/") != strings.HasPrefix(got, "conf/") {
				t.Errorf("%s of a key of %d characters is shown as %q", form, len(key), got)
			}
		}
	}
}

// test:leaks-ordinary-names-stay-readable (D-721): paths of real repositories
// are shown as they are.
func TestLeaksOrdinaryNamesStayReadable(t *testing.T) {
	t.Parallel()
	sc, err := textScanner(privguard.PushGate{BuiltinOnly: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields(`
		AGENTS.md go.sum .github/workflows/ci.yml .gitleaks.toml spec/decisions/D-203-D-300.yaml
		internal/app/e2e/notice/blueprint_handoff_buttons_test.go internal/pipeline/bpapply/allowmark_test.go
		internal/workspace/leaks/approvals.go internal/secrets/secrets_test.go internal/harness/claude/tokenusage.go
		docs/dev/2026-12-31-task-734-key-block-approval.md db/migrations/20261231094512_add_api_key_to_users.sql
		config/projects/foreman.terms.txt web/src/components/AccessTokenSettingsDialog.test.tsx
		web/public/fonts/inter-v13-latin-600.woff2 src/main/java/com/example/auth/OAuth2AuthorizationServerConfiguration.java
		charts/app/templates/external-secret.yaml pkg/apis/secrets/v1beta1/zz_generated.deepcopy.go
		testdata/x86_64-unknown-linux-gnu/libfoo.so.1.2.3 node_modules/@babel/plugin-transform-arrow-functions/lib/index.js
		android/app/src/main/res/mipmap-xxxhdpi/ic_launcher_round.png ios/Runner.xcodeproj/project.pbxproj
		packages/i18n/locales/zh-Hans/passwordReset.json third_party/sha256/sha256_arm64_neon.s 文档/密钥轮换说明.md`) {
		if got := maskName(sc, name); got != name {
			t.Errorf("%s is shown as %q", name, got)
		}
	}
}
