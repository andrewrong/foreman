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
)

// outDaemon serves one foremand whose prod hook answers http with reply and
// records the requests it saw.
func outDaemon(t *testing.T, reply string) *[]server.ProdRequest {
	t.Helper()
	home := prodHome(t)
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	var got []server.ProdRequest
	src := server.Source{Prod: &server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		got = append(got, r)
		return reply, nil
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	t.Setenv("FOREMAN_CALLER", "ann")
	return &got
}

// D-448: --out asks the daemon for file output, writes the whole body to the
// file (0600, relative paths against the cwd) and prints only a summary.
// test:prod-cli-out-writes-file
func TestProdCliOutWritesFile(t *testing.T) {
	body := strings.Repeat("{\"k\":1}\n", 200000) + "END\n"
	got := outDaemon(t, tools.FormatFileReply(tools.FileReply{Status: 200, ContentType: "application/json", Body: []byte(body)}))
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("page.json", []byte(strings.Repeat("old", 10<<20/3)), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"prod", "demo", "http", "web", "/page", "--out", "page.json"}, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if len(*got) != 1 || !(*got)[0].ToFile || (*got)[0].Path != "/page" {
		t.Errorf("daemon saw %+v", *got)
	}
	data, err := os.ReadFile(filepath.Join(dir, "page.json"))
	if err != nil || string(data) != body {
		t.Fatalf("file has %d bytes, want %d: %v", len(data), len(body), err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "page.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	s := out.String()
	for _, want := range []string{"HTTP 200", "application/json", "1600004", "truncated: no", filepath.Join(dir, "page.json")} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "END") || strings.Contains(s, "\"k\"") || len(s) > 400 {
		t.Errorf("stdout carries the body (%d bytes)", len(s))
	}
}

// D-448: a body cut at the 16 MiB cap is flagged in the summary.
// test:prod-cli-out-says-truncated
func TestProdCliOutSaysTruncated(t *testing.T) {
	outDaemon(t, tools.FormatFileReply(tools.FileReply{Status: 200, ContentType: "text/plain", Truncated: true, Body: []byte("abc")}))
	f := filepath.Join(t.TempDir(), "o.txt")
	var out, errb bytes.Buffer
	if code := run([]string{"prod", "demo", "http", "web", "--out", f, "/p"}, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "truncated: yes") || !strings.Contains(out.String(), "16 MiB") {
		t.Errorf("summary:\n%s", out.String())
	}
}

// D-448: only a regular file is created or overwritten: a directory or a
// symlink is refused before the daemon is asked, and the link's target is
// left alone.
// test:prod-cli-out-refuses-link-and-dir
func TestProdCliOutRefusesLinkAndDir(t *testing.T) {
	got := outDaemon(t, tools.FormatFileReply(tools.FileReply{Status: 200, Body: []byte("pwned")}))
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, link} {
		var out, errb bytes.Buffer
		if code := run([]string{"prod", "demo", "http", "web", "/p", "--out", p}, &out, &errb); code != 1 || out.Len() != 0 || errb.Len() == 0 {
			t.Errorf("%s: code %d, stdout %q, stderr %q", p, code, out.String(), errb.String())
		}
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Errorf("symlink target overwritten: %q", b)
	}
	if len(*got) != 0 {
		t.Errorf("the daemon was asked %d times", len(*got))
	}
}

// D-448: --out belongs to http only and needs a file name.
// test:prod-cli-out-http-only
func TestProdCliOutHttpOnly(t *testing.T) {
	for _, args := range [][]string{
		{"prod", "demo", "list", "--out", "f"},
		{"prod", "demo", "log", "api", "--out", "f"},
		{"prod", "demo", "http", "web", "--out"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: code %d", args, code)
		}
	}
}
