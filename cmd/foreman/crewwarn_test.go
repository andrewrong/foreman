package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:config-check-warns-crew-names (D-616): `foreman config check` stays
// green (exit 0) but warns, in Chinese, for every CREW_* reference left in
// services.toml and config/env/*.env, naming the file and line; a clean config
// prints no warning.
func TestConfigCheckWarnsCrewNames(t *testing.T) {
	home := keeperHome(t, appService+"\n# old: $CREW_SERVICE_DIR in a comment is not a reference to chase\n")
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	if code := run([]string{"config", "check"}, &out, &errb); code != 0 || strings.Contains(out.String(), "CREW_") {
		t.Fatalf("clean config: exit %d out %q err %q", code, out.String(), errb.String())
	}
	envFile := filepath.Join(home, "config", "env", "web.env")
	testkit.WriteFile(t, envFile, "FOO=1\nBAR=$CREW_IMAGE\n")
	out.Reset()
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, appService+"migrate = [\"sh\", \"-c\", \". $CREW_SECRETS/$CREW_SERVICE.env\"]\n")}, &out, &errb); code != 0 {
		t.Fatalf("exit %d %q", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{"警告", "CREW_SECRETS", "CREW_SERVICE", "web.env:2", "CREW_IMAGE", "KEEPER_"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
}
