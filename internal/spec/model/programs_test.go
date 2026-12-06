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
