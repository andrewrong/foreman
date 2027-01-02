package suite

import (
	"slices"
	"testing"
)

// test:l0-concise-argv (D-224 4): the tools' own flags are added after the
// subcommand, behind launchers too, and never twice or over the project's own.
func TestL0ConciseArgv(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"golangci", []string{"golangci-lint", "run", "./..."},
			[]string{"golangci-lint", "run", "--allow-serial-runners", "--output.text.print-issued-lines=false", "--output.text.colors=false", "./..."}},
		{"launcher", []string{"go", "tool", "golangci-lint", "run"},
			[]string{"go", "tool", "golangci-lint", "run", "--allow-serial-runners", "--output.text.print-issued-lines=false", "--output.text.colors=false"}},
		{"own colors", []string{"golangci-lint", "run", "--output.text.colors=true"},
			[]string{"golangci-lint", "run", "--allow-serial-runners", "--output.text.print-issued-lines=false", "--output.text.colors=true"}},
		{"arch", []string{"go-arch-lint", "check"}, []string{"go-arch-lint", "check", "--output-color=false"}},
		{"not a lint run", []string{"golangci-lint", "version"}, []string{"golangci-lint", "version"}},
		{"other", []string{"go", "vet", "./..."}, []string{"go", "vet", "./..."}},
	}
	for _, c := range cases {
		got := Concise(c.in)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if again := Concise(got); !slices.Equal(again, got) {
			t.Errorf("%s: not idempotent: %q", c.name, again)
		}
	}
}
