package opscmd_test

import (
	"bytes"
	"context"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// foreman agy sends window, model and prompt to the daemon (D-426).
// test:window-agy-cli (D-426)
func TestWindowAgyCLI(t *testing.T) {
	home := clitest.ShortHome(t)
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_ROLE", "req-a")
	src := server.Source{WindowCap: func(_ context.Context, w, c, arg, in string) (string, error) {
		return w + "|" + c + "|" + arg + "|" + in, nil
	}}
	clitest.ServeSource(t, home, src)
	var out, errb bytes.Buffer
	if code := run([]string{"agy", "-m", "m1", "q"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "req-a|agy|m1|q") {
		t.Errorf("%d %q %q", code, out.String(), errb.String())
	}
}
