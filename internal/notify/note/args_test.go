package note

import (
	"errors"
	"reflect"
	"testing"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

func TestParseArgs(t *testing.T) {
	two := []ask.Option{{ID: "go", Label: "部署"}, {ID: "wait", Label: "再等等"}}
	ok := map[string]struct {
		in   []string
		want Args
	}{
		"text":      {[]string{"a", "b"}, Args{Text: "a b"}},
		"ask":       {[]string{"--ask", "Q-1", "x"}, Args{Text: "x", AskID: "Q-1"}},
		"ask=":      {[]string{"--ask=Q-1", "x"}, Args{Text: "x", AskID: "Q-1"}},
		"dashdash":  {[]string{"--", "--help"}, Args{Text: "--help"}},
		"default":   {[]string{"--decide", "q"}, Args{Text: "q", Decide: true, Options: DefaultOptions()}},
		"options":   {[]string{"--decide=q", "--option", "go=部署", "--option=wait=再等等"}, Args{Text: "q", Decide: true, Options: two}},
		"three":     {[]string{"--decide", "q", "--option", "a=x", "--option", "b=y", "--option", "c=z"}, Args{Text: "q", Decide: true, Options: []ask.Option{{ID: "a", Label: "x"}, {ID: "b", Label: "y"}, {ID: "c", Label: "z"}}}},
		"trimmed":   {[]string{"--decide", " q ", "--option", " a = x ", "--option", "b=y"}, Args{Text: "q", Decide: true, Options: []ask.Option{{ID: "a", Label: "x"}, {ID: "b", Label: "y"}}}},
		"leading -": {[]string{"-"}, Args{Text: "-"}},
	}
	for name, c := range ok {
		if got, err := ParseArgs(c.in); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, %v; want %+v", name, got, err, c.want)
		}
	}
	for _, in := range [][]string{{"--help"}, {"-h"}, {"--ask", "Q", "--help"}} {
		if _, err := ParseArgs(in); !errors.Is(err, ErrHelp) {
			t.Errorf("%v: err %v, want help", in, err)
		}
	}
	bad := [][]string{
		{}, {"  "}, {"--bogus"}, {"-x", "t"}, {"--verbose", "t"}, {"--ask"}, {"--ask", "Q"}, {"--ask", " ", "t"},
		{"--decide"}, {"--decide", " "}, {"--decide", "q", "extra", "text"}, {"--option", "a=b", "text"},
		{"--decide", "q", "--ask", "Q-x"},
	}
	for _, in := range bad {
		if _, err := ParseArgs(in); !errors.Is(err, ErrUsage) {
			t.Errorf("%v: err %v, want usage", in, err)
		}
	}
	badOpts := map[string][]string{
		"no label":       {"a=x", "nolabel=", "c=y"},
		"no equals":      {"a=x", "nolabel"},
		"pipe in id":     {"a|b=x", "c=y"},
		"too many":       {"a=1", "b=2", "c=3", "d=4"},
		"one is no pick": {"a=x"},
	}
	for name, opts := range badOpts {
		in := []string{"--decide", "q"}
		for _, o := range opts {
			in = append(in, "--option", o)
		}
		if _, err := ParseArgs(in); err == nil || errors.Is(err, ErrUsage) {
			t.Errorf("%s: err %v, want an option error", name, err)
		}
	}
	if _, err := ParseArgs([]string{"--decide", "q", "--option", "a=x", "--option", "a=y"}); err == nil {
		t.Error("duplicate option ids accepted")
	}
}
