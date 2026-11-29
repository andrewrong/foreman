package policy

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// D-102: ShortTmp is the session's TMPDIR, writable and readable, and
// RunTmp keeps HOME and the caches.
func TestShortTmpIsTmpdirAndAllowWrite(t *testing.T) {
	f := newFixture(t)
	short := f.p("s")
	if err := os.MkdirAll(short, 0o700); err != nil {
		t.Fatal(err)
	}
	f.in.ShortTmp = short
	p := mustNew(t, f.in)
	env := strings.Join(p.Env(), "\n")
	for _, want := range []string{"TMPDIR=" + short, "CLAUDE_TMPDIR=" + short, "CLAUDE_CODE_TMPDIR=" + short, "TMPPREFIX=" + short + "/zsh", "HOME=" + p.Home()} {
		if !strings.Contains(env, want+"\n") && !strings.HasSuffix(env, want) {
			t.Errorf("env lacks %q", want)
		}
	}
	if !strings.HasPrefix(p.Home(), f.in.RunTmp) {
		t.Errorf("HOME %s left the run dir %s", p.Home(), f.in.RunTmp)
	}
	if !slices.Contains(p.AllowReadPaths(), short) {
		t.Errorf("allowRead %v lacks %s", p.AllowReadPaths(), short)
	}
	js, err := p.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), short) || !strings.Contains(string(js), f.in.RunTmp) {
		t.Errorf("settings lack ShortTmp or RunTmp:\n%s", js)
	}
}

func TestShortTmpTooLongRejected(t *testing.T) {
	f := newFixture(t)
	long := f.p("s/" + strings.Repeat("x", MaxShortTmpLen))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	f.in.ShortTmp = long
	if _, err := New(f.in); err == nil {
		t.Fatalf("ShortTmp of %d bytes accepted", len(long))
	}
}

// D-103: loopback binding also lets the Run bind and reach unix sockets, but
// only under its own TMPDIR and run directory; without it, none.
func TestUnixSocketsFollowLocalBind(t *testing.T) {
	f := newFixture(t)
	short := f.p("s")
	if err := os.MkdirAll(short, 0o700); err != nil {
		t.Fatal(err)
	}
	f.in.ShortTmp = short
	sockets := func(in Inputs) []string {
		js, err := mustNew(t, in).SettingsJSON()
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Network struct {
				AllowUnixSockets []string `json:"allowUnixSockets"`
			} `json:"network"`
		}
		if err := json.Unmarshal(js, &s); err != nil {
			t.Fatal(err)
		}
		return s.Network.AllowUnixSockets
	}
	if got := sockets(f.in); len(got) != 0 {
		t.Errorf("local_bind off: allowUnixSockets %v, want none", got)
	}
	f.in.LocalBind = true
	if got, want := sockets(f.in), []string{f.in.RunTmp, short}; !slices.Equal(got, want) {
		t.Errorf("local_bind on: allowUnixSockets %v, want %v", got, want)
	}
}
