package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// longHome makes a FOREMAN_HOME of exactly n bytes under /tmp, the longest
// the daemon accepts being 55.
func longHome(t *testing.T, n int) string {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "fmh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	home := root + "/" + strings.Repeat("h", n-len(root)-1)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

// The OB-13 base run of a language works for a longest accepted home and long
// project and language names: the run directory must stay inside the 70 byte
// RunTmp limit of the sandbox policy (unix socket path), and two projects or
// a health check and a language run never share a directory.
func TestBaseLangRunDirFitsSocketLimit(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	head, err := w.git.Line(context.Background(), w.sess.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	home := longHome(t, 55)
	// HealthRunDir makes its short directories under /tmp, outside the home.
	t.Cleanup(func() {
		for _, c := range [][2]string{{"optdesk-with-a-long-name", "python"}, {"optdesk-with-a-long-name", "typescript"},
			{"x", ""}, {"x", "python"}, {"x-python", ""}, {"y", "python"}} {
			if d, err := HealthRunDir(home, c[0], c[1]); err == nil {
				os.RemoveAll(d)
			}
		}
	})
	mise := map[string]bool{"go": true, "node": true, "uv": true}
	for _, lang := range []string{"python", "typescript"} {
		var p model.Profile
		for _, c := range testProfiles() {
			if c.Lang == lang {
				p = c
			}
		}
		got := BaseLang(context.Background(), w.env, BaseRequest{Head: head, Home: home, Project: "optdesk-with-a-long-name",
			Profile: p, Mise: mise})
		if !got.OK {
			t.Errorf("%s base run: %q", lang, got.Detail)
		}
		dir, _ := HealthRunDir(home, "optdesk-with-a-long-name", lang)
		if _, err := os.Stat(filepath.Join(dir, "l0")); err == nil {
			t.Errorf("%s base run left its checkout in %s", lang, dir)
		}
	}
	dirs := map[string]string{}
	for _, c := range [][2]string{{"x", ""}, {"x", "python"}, {"x-python", ""}, {"y", "python"}} {
		d, err := HealthRunDir(home, c[0], c[1])
		if err != nil {
			t.Fatal(err)
		}
		if prev, dup := dirs[d]; dup {
			t.Errorf("%v and %v share %s", c, prev, d)
		}
		dirs[d] = strings.Join(c[:], "/")
	}
}

// OB-13 and the [[ci]] candidates (D-192): once the owner has put a command
// into [[ci]] l0, the base run of a language runs that exact argv through the
// real launcher, and a failing one fails the language with the command in the
// detail.
func TestBaseLangRunsProjectCiCommands(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	head, err := w.git.Line(context.Background(), w.sess.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	home := longHome(t, 40)
	t.Cleanup(func() {
		if d, err := HealthRunDir(home, "ci-cmds", "python"); err == nil {
			os.RemoveAll(d)
		}
	})
	var p model.Profile
	for _, c := range testProfiles() {
		if c.Lang == "python" {
			p = c
		}
	}
	run := func(ov map[string]model.ProfileOverride) model.LangBase {
		return BaseLang(context.Background(), w.env, BaseRequest{Head: head, Home: home, Project: "ci-cmds", Profile: p,
			Override: ov, Mise: map[string]bool{"uv": true}})
	}
	if got := run(wideOverride([]string{"sh", "-c", "exit 0"})); !got.OK {
		t.Errorf("passing [[ci]] command: %+v", got)
	}
	got := run(wideOverride([]string{"sh", "-c", "echo ci-candidate-broke; exit 3"}))
	if got.OK || !strings.Contains(got.Detail, "ci-candidate-broke") {
		t.Errorf("failing [[ci]] command: %+v", got)
	}
}
