package devcmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/cli/clitest"
)

// test:privguard-lists-command (D-714, D-718, D-721): the word lists are judged
// as the gate judges them, printing file, line and kind of problem; every list
// read is named with its number of words, a project without one is named, and no
// word is printed.
func TestPrivguardListsCommand(t *testing.T) {
	home := homeWithTerms(t, "")
	t.Setenv("FOREMAN_HOME", home)
	clitest.WriteConfig(t, home, map[string]string{"projects/pub.toml": "", "projects/bare.toml": "", "projects/also.toml": ""}) // beside the fixture's foreman
	const without = "没有自己词表的项目：also、bare、foreman\n"
	for _, c := range []struct {
		name, global, project string
		code                  int
		want                  string
	}{
		{"good lists", "# c\nC#\nzorkmid # money\n", "quux\n", 0, "config/sensitive-terms.txt：2 个词\nconfig/projects/pub.terms.txt：1 个词\n"},
		{"problems", "# c\nzorkmid // money\n", "ok\nquux\rplan\n", 1, "config/sensitive-terms.txt：1 个词\nconfig/sensitive-terms.txt:2: comment after the word\n" +
			"config/projects/pub.terms.txt：3 个词\nconfig/projects/pub.terms.txt:2: carriage return without line feed\n"},
		// A line that may be a word is named, and is no failure (D-718).
		{"suspicious line", "zorkmid#money\n", "quux\n", 0, "config/sensitive-terms.txt：1 个词\nconfig/sensitive-terms.txt:1: warning: # inside the word, not a comment\n" +
			"config/projects/pub.terms.txt：1 个词\n"},
		{"empty global list", "# nothing\n", "quux\n", 1, "config/sensitive-terms.txt：0 个词\nconfig/sensitive-terms.txt:0: no word\nconfig/projects/pub.terms.txt：1 个词\n"},
	} {
		clitest.WriteConfig(t, home, map[string]string{"sensitive-terms.txt": c.global, "projects/pub.terms.txt": c.project})
		var out, errb bytes.Buffer
		if code := run([]string{"privguard", "lists"}, &out, &errb); code != c.code || out.String() != c.want+without || errb.Len() != 0 {
			t.Errorf("%s: code %d\n%s%s", c.name, code, out.String(), errb.String())
		}
	}
	// A global list that is not there is not one that was read.
	if err := os.Remove(filepath.Join(home, "config", "sensitive-terms.txt")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"privguard", "lists"}, &out, &out); code != 1 || !strings.HasPrefix(out.String(), "config/sensitive-terms.txt:0: no word\n") {
		t.Errorf("no global list: code %d\n%s", code, out.String())
	}
}
