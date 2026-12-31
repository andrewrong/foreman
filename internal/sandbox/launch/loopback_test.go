package launch

import (
	"context"
	"encoding/base64"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

func localBind(in *policy.Inputs) { in.LocalBind = true }

func ports(p ...int) func(context.Context) ([]int, error) {
	return func(context.Context) ([]int, error) { return p, nil }
}

// preload decodes the node --import module of a started srt command.
func preload(t *testing.T, s Spec) string {
	t.Helper()
	for i, a := range s.Args {
		if a == "--import" && i+1 < len(s.Args) {
			b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s.Args[i+1], "data:text/javascript;base64,"))
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
	return ""
}

// D-650: a local_bind sandbox starts srt with the denies for every port that is
// listening or configured as a live service.
func TestLocalBindSandboxDeniesLivePorts(t *testing.T) {
	node := t.TempDir()
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt only")
	}
	fr := &fakeRunner{}
	l := Launcher{SrtPath: "/opt/srt", NodeDir: node, Runner: fr,
		Listening: ports(5432, 8080), KnownPorts: func() ([]int, error) { return []int{27740, 8080}, nil }}
	if _, err := l.Run(context.Background(), newPolicy(t, localBind), []string{"true"}, IO{}); err != nil {
		t.Fatal(err)
	}
	got := fr.got[0]
	if got.Path != filepath.Join(node, "node") || got.Args[0] != "--import" || got.Args[2] != "/opt/srt" {
		t.Fatalf("started %s %q", got.Path, got.Args)
	}
	js := preload(t, got)
	for _, p := range []string{"5432", "8080", "27740"} {
		if n := strings.Count(js, `(remote ip \"localhost:`+p+`\")`); n != 1 {
			t.Errorf("%d denies of port %s:\n%s", n, p, js)
		}
	}
}

// Without local_bind the sandbox reaches no local port anyway: nothing changes.
func TestNoLocalBindSandboxUnchanged(t *testing.T) {
	node := t.TempDir()
	fr := &fakeRunner{}
	l := Launcher{SrtPath: "/opt/srt", NodeDir: node, Runner: fr,
		Listening: func(context.Context) ([]int, error) { return nil, errors.New("must not be asked") }}
	if _, err := l.Run(context.Background(), newPolicy(t), []string{"true"}, IO{}); err != nil {
		t.Fatal(err)
	}
	if got := fr.got[0]; got.Args[0] != "/opt/srt" {
		t.Errorf("args %q", got.Args)
	}
}

// D-650 fail closed: no port list, or no node to patch srt with, starts nothing.
func TestLocalBindSandboxRefusedWithoutPortList(t *testing.T) {
	node := t.TempDir()
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt only")
	}
	broken := func(context.Context) ([]int, error) { return nil, errors.New("netstat broke") }
	for name, tc := range map[string]struct {
		l    Launcher
		want string
	}{
		"listening": {Launcher{SrtPath: "/opt/srt", NodeDir: node, Listening: broken}, "netstat broke"},
		"known": {Launcher{SrtPath: "/opt/srt", NodeDir: node, Listening: ports(1),
			KnownPorts: func() ([]int, error) { return nil, errors.New("services.toml broke") }}, "services.toml broke"},
		"no node": {Launcher{SrtPath: "/opt/srt", Listening: ports(1)}, "node_dir"},
	} {
		fr := &fakeRunner{}
		tc.l.Runner = fr
		_, err := tc.l.Run(context.Background(), newPolicy(t, localBind), []string{"true"}, IO{})
		if err == nil || !strings.Contains(err.Error(), tc.want) || len(fr.got) != 0 {
			t.Errorf("%s: err %v, started %d", name, err, len(fr.got))
		}
	}
}

func TestNetstatListeningPortsParsed(t *testing.T) {
	out := `Active Internet connections (including servers)
Proto Recv-Q Send-Q  Local Address          Foreign Address        (state)
tcp4       0      0  127.0.0.1.5432         *.*                    LISTEN
tcp46      0      0  *.3000                 *.*                    LISTEN
tcp6       0      0  ::1.5432               *.*                    LISTEN
tcp4       0      0  10.0.0.2.50000         10.0.0.3.443           ESTABLISHED
udp4       0      0  *.5353                 *.*
`
	got, err := parseListening(out)
	if err != nil || len(got) != 3 || got[0] != 5432 || got[1] != 3000 || got[2] != 5432 {
		t.Errorf("ports %v, err %v", got, err)
	}
	for _, bad := range []string{"", "something else\n", strings.SplitAfter(out, "(state)\n")[0]} {
		if _, err := parseListening(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
