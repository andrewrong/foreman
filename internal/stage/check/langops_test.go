package check

import (
	"os"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// longHome makes a FOREMAN_HOME of exactly n bytes under /tmp, the longest
// the daemon accepts being 55.
func longHome(t *testing.T, n int) string {
	t.Helper()
	root := testkit.ShortDir(t, "fmh")
	home := root + "/" + strings.Repeat("h", n-len(root)-1)
	testkit.Mkdir(t, home)
	return home
}

// The run directories of a project work for a longest accepted home and long
// names: each stays inside the 70 byte RunTmp limit of the sandbox policy (unix
// socket path), and a health check and a second run never share one.
func TestHealthRunDirFitsSocketLimit(t *testing.T) {
	t.Parallel()
	home := longHome(t, 55)
	dirs := map[string]string{}
	for _, c := range [][2]string{{"optdesk-with-a-long-name", "rehearse"}, {"x", ""}, {"x", "python"}, {"x-python", ""}, {"y", "python"}} {
		d, err := HealthRunDir(home, c[0], c[1])
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) }) // HealthRunDir makes these under /tmp
		if prev, dup := dirs[d]; dup {
			t.Errorf("%v and %v share %s", c, prev, d)
		}
		if len(d) > 70 {
			t.Errorf("%v: %d bytes: %s", c, len(d), d)
		}
		dirs[d] = strings.Join(c[:], "/")
	}
}
