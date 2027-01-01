package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:web-keeper-health (D-728): one URL of `foreman web` tells an external
// script whether keeper is alive and doing its rounds.
func TestWebKeeperHealth(t *testing.T) {
	t.Parallel()
	addr := freePort(t)
	home := webHome(t, fmt.Sprintf("\n[web]\nlisten = %q\n", addr))
	start := time.Date(2027, 1, 1, 3, 4, 5, 0, time.UTC)
	clk := clock.NewFake(start)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan int, 1)
	var errb bytes.Buffer
	go func() { done <- serveWebAt(ctx, home, clk, &errb, ready) }()
	select {
	case <-ready:
	case rc := <-done:
		t.Fatalf("exited %d: %s", rc, errb.String())
	}
	defer func() { cancel(); <-done }()

	check := func(step, method, path string, wantCode int, wantBody string) {
		t.Helper()
		req, err := http.NewRequest(method, "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != wantCode || string(b) != wantBody {
			t.Errorf("%s: %s %s = %d %q, want %d %q", step, method, path, resp.StatusCode, b, wantCode, wantBody)
		}
	}
	get := func(step string, wantCode int, wantBody string) {
		t.Helper()
		check(step, "GET", "/healthz/keeper", wantCode, wantBody)
		check(step, "HEAD", "/healthz/keeper", wantCode, "")
		check(step, "GET", "/healthz", 200, "ok\n") // the web process itself stays healthy
	}

	get("no lock file", 503, "keeper not running\n")
	testkit.Mkdir(t, filepath.Join(home, "run"))
	lock := filepath.Join(home, "run", "keeper.lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	supervise.RoundDone(home, start)
	get("lock not held", 503, "keeper not running\n")

	clitest.HoldKeeperLock(t, home)
	get("round done", 200, "keeper ok: last round 2027-01-01T03:04:05Z, next due 2027-01-01T03:14:05Z\n")
	clk.Advance(supervise.StallAfter)
	get("at due", 200, "keeper ok: last round 2027-01-01T03:04:05Z, next due 2027-01-01T03:14:05Z\n")
	clk.Advance(time.Second)
	get("past due", 503, "keeper stalled: last round 2027-01-01T03:04:05Z, was due 2027-01-01T03:14:05Z\n")

	round := filepath.Join(home, "run", "keeper-round.json")
	remove := func() {
		if err := os.RemoveAll(round); err != nil {
			t.Fatal(err)
		}
	}
	const noRecord = "keeper round record missing or unreadable\n"
	remove()
	get("record missing", 503, noRecord)
	for _, bad := range []string{"", "{", "{}"} {
		if err := os.WriteFile(round, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		get("record "+bad, 503, noRecord)
	}
	remove()
	testkit.Mkdir(t, round)
	get("record is a directory", 503, noRecord)
	remove()

	supervise.RoundStarting(home, clk.Now())
	get("starting", 200, "keeper ok: no round finished yet, next due 2027-01-01T03:24:06Z\n")
	clk.Advance(supervise.StallAfter + time.Second)
	get("first round hung", 503, "keeper stalled: no round finished yet, was due 2027-01-01T03:24:06Z\n")

	supervise.RoundDone(home, clk.Now())
	if err := os.Chmod(lock, 0); err != nil {
		t.Fatal(err)
	}
	get("lock unreadable", 503, "keeper state unreadable\n")
}
