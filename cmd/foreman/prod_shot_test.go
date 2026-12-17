package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/prod/tools"
	"github.com/andrewrong/foreman/prompts"
)

// D-503: foreman prod shot forwards one call to foremand; the PNG the daemon
// returns lands in the caller's TMPDIR and stdout carries the status line, the
// path and what the page logged, not the image.
func TestProdShotCliWritesPngUnderTmpdir(t *testing.T) {
	home := prodHome(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), 1, 2, 3)
	var got []server.ProdRequest
	src := server.Source{Prod: &server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		got = append(got, r)
		return tools.FormatShotReply(tools.ShotReply{Text: "HTTP 200 shot of web /p (width 390, 11 bytes)\nconsole: page boom\nfailed: GET /x.png -> 404", PNG: png}), nil
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	defer func() { cancel(); <-done }()

	t.Setenv("FOREMAN_CALLER", "ann")
	var out, errb bytes.Buffer
	if code := run([]string{"prod", "demo", "shot", "web", "/p", "--width", "390"}, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if want := (server.ProdRequest{Project: "demo", Tool: "shot", Target: "web", Path: "/p", Width: 390, As: "ann"}); got[0] != want {
		t.Errorf("daemon saw %+v, want %+v", got[0], want)
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "*", "foreman-shot-*.png"))
	direct, _ := filepath.Glob(filepath.Join(tmp, "foreman-shot-*.png"))
	files = append(files, direct...)
	if len(files) != 1 {
		t.Fatalf("png files under TMPDIR = %v\nstdout: %s", files, out.String())
	}
	if data, _ := os.ReadFile(files[0]); !bytes.Equal(data, png) {
		t.Errorf("the file is not the daemon's png")
	}
	for _, want := range []string{"HTTP 200", "file: ", "foreman-shot-", "console: page boom", "failed: GET /x.png -> 404"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "PNG") {
		t.Errorf("stdout carries the image:\n%q", out.String())
	}

	own := filepath.Join(tmp, "mobile.png")
	out.Reset()
	if code := run([]string{"prod", "demo", "shot", "web", "--out", own}, &out, &errb); code != 0 {
		t.Fatalf("--out: code %d, stderr %q", code, errb.String())
	}
	if _, err := os.Stat(own); err != nil || !strings.Contains(out.String(), "mobile.png") {
		t.Errorf("--out file: %v\n%s", err, out.String())
	}
	n := len(got)
	errb.Reset()
	if code := run([]string{"prod", "demo", "shot", "web", "--out", filepath.Join(t.TempDir(), "x.png")}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "TMPDIR") || len(got) != n {
		t.Errorf("--out outside TMPDIR: code %d, stderr %q, calls %d (was %d)", code, errb.String(), len(got), n)
	}
	for _, args := range [][]string{
		{"prod", "demo", "shot"}, {"prod", "demo", "shot", "web", "/p", "extra"}, {"prod", "demo", "shot", "web", "--width", "abc"},
		{"prod", "demo", "shot", "web", "--width", "0"}, {"prod", "demo", "http", "web", "--width", "390"}, {"prod", "demo", "shot", "web", "--since", "1h"},
	} {
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: code %d, want a usage error", args, code)
		}
	}
}

// D-503: shot is in the single prod command list, so the usage a caller sees
// and the rules rendered for every role both carry it, and the parser takes
// the form that list advertises.
func TestProdShotInUsage(t *testing.T) {
	var shot string
	for _, c := range prompts.DefaultProdCommands() {
		if strings.HasPrefix(c.Usage, "shot ") {
			shot = c.Usage
		}
	}
	if shot == "" {
		t.Fatal("the prod command list has no shot")
	}
	var out, errb bytes.Buffer
	if code := run([]string{"prod"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), shot) {
		t.Errorf("usage (code %d) lacks %q:\n%s", code, shot, errb.String())
	}
	if rules := prompts.ProdHelp("foreman", nil); !strings.Contains(rules, "`"+shot+"`") {
		t.Errorf("the rules every role reads lack %q:\n%s", shot, rules)
	}
	req, _, ok := parseProd([]string{"demo", "shot", "web", "/p", "--width", "390"})
	if !ok || req.Tool != "shot" || req.Target != "web" || req.Path != "/p" || req.Width != 390 {
		t.Errorf("the advertised form does not parse: ok=%v %+v", ok, req)
	}
}
