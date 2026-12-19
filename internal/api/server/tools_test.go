package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:tools-route (D-537): /v1/tools carries op, tool and version to the
// daemon's hook, a refusal is a 409 with its text, an unwired daemon is 501, and
// the status snapshot carries the tools line.
func TestToolsRoute(t *testing.T) {
	var got [3]string
	src := Source{
		Tools: func(_ context.Context, op, tool, version string) (string, error) {
			got = [3]string{op, tool, version}
			if tool == "ruby" {
				return "", errors.New("未知工具 \"ruby\"")
			}
			return "ok " + tool, nil
		},
		ToolsLine: func() string { return "工具版本：已设 1/9 项" },
		Work:      newWork(t), Clock: clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)), Home: t.TempDir(), Loc: time.UTC,
	}
	srv := httptest.NewServer(src.Handler())
	defer srv.Close()
	post := func(body string) (int, string) {
		r, err := http.Post(srv.URL+ToolsPath, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	if code, body := post(`{"op":"set","tool":"go","version":"1.27.9"}`); code != 200 || !strings.Contains(body, "ok go") || got != [3]string{"set", "go", "1.27.9"} {
		t.Fatalf("set: %d %s %v", code, body, got)
	}
	if code, body := post(`{"op":"set","tool":"ruby","version":"3"}`); code != http.StatusConflict || !strings.Contains(body, "ruby") {
		t.Fatalf("refusal: %d %s", code, body)
	}
	st, err := src.Snapshot(context.Background())
	if err != nil || st.Tools != "工具版本：已设 1/9 项" {
		t.Fatalf("status tools line %q: %v", st.Tools, err)
	}
	bare := httptest.NewServer(Source{}.Handler())
	defer bare.Close()
	r, err := http.Post(bare.URL+ToolsPath, "application/json", strings.NewReader(`{"op":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusNotImplemented {
		t.Fatalf("unwired: %d", r.StatusCode)
	}
}
