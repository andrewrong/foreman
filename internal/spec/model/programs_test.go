package model

import (
	"strings"
	"testing"
)

// test:acceptance-programs-extract (D-309): the first program word of every
// shell segment, without cd and builtins, env assignments or paths.
func TestAcceptanceProgramsExtract(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"pytest pyside/tests -k x", []string{"pytest"}},
		{"cd pyside && uv run pytest -k x", []string{"uv"}},
		{"cd a && test -f b && go vet ./... ; echo done", []string{"go"}},
		{"FOO=1 BAR=2 make check", []string{"make"}},
		{"a x && b y | c z", []string{"a", "b", "c"}},
		{"export A=1 && [ -d x ] && true", nil},
		{"./run.sh && /usr/bin/env x", nil},
		{"pytest -k 'a && b'", []string{"pytest"}},
		{"go vet && go build", []string{"go"}},
	}
	for _, c := range cases {
		got := AcceptancePrograms(c.cmd)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%q: got %v, want %v", c.cmd, got, c.want)
		}
	}
}

// test:acceptance-programs-parse-shell (D-451): the programs come from a real
// shell parse, so redirections, command substitutions and backgrounding are
// understood instead of split at every & and $(.
func TestAcceptanceProgramsParseShell(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"go test ./... -v 2>&1 | grep PASS", []string{"go", "grep"}},
		{"n=$(cat $(git ls-files '*.go') | wc -l)", []string{"cat", "git", "wc"}},
		{"cat x | nonexistentcmd", []string{"cat", "nonexistentcmd"}},
		{"echo $(nonexistentcmd --x)", []string{"nonexistentcmd"}},
		{"echo `nonexistentcmd`", []string{"nonexistentcmd"}},
		{"diff <(sort a) <(sort b)", []string{"diff", "sort"}},
		{"(cd d && make) ; true", []string{"make"}},
		{"make &> out.log", []string{"make"}},
		{"make >file 2>/dev/null", []string{"make"}},
		{"grep x <<< hello", []string{"grep"}},
		{"server & curl localhost", []string{"server", "curl"}},
		{"sleep 1 &", []string{"sleep"}},
		{"$tool run", nil},
		{"\"go\" test", []string{"go"}},
		{"go test\nmake x", []string{"go", "make"}},
		{"n=$(echo 1)", nil},
		{"ulimit -n 64; alias m=x; readonly A; make", []string{"make"}},
		{"snap() { git ls-files; }; snap; snap", []string{"git"}},
	}
	for _, c := range cases {
		got, err := ParseAcceptancePrograms(c.cmd)
		if err != nil {
			t.Errorf("%q: unexpected error %v", c.cmd, err)
			continue
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%q: got %v, want %v", c.cmd, got, c.want)
		}
	}
	for _, bad := range []string{"echo 'unterminated", "go test && && x", "echo $(cat x"} {
		if _, err := ParseAcceptancePrograms(bad); err == nil {
			t.Errorf("%q: want a parse error", bad)
		}
	}
}
