package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sort"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/peek"
	"github.com/andrewrong/foreman/internal/web"
)

// runWeb is `foreman web` (D-490): the read-only web console process. The
// keeper supervises it; tailnet forwarding (external) points at web.listen.
func runWeb(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: foreman web")
		return 2
	}
	home, err := clicore.ForemanHome()
	if err != nil {
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveWeb(ctx, home, stderr, nil)
}

// serveWeb serves until ctx ends. ready, when non-nil, receives the address
// once the listener is up. It needs no web config: the listener is
// loopback (the config check refuses anything else).
func serveWeb(ctx context.Context, home string, stderr io.Writer, ready chan<- string) int {
	return serveWebAt(ctx, home, clock.Real(), stderr, ready)
}

// serveWebAt is serveWeb with the clock the web judges time by (history
// windows, generated_at).
func serveWebAt(ctx context.Context, home string, clk clock.Clock, stderr io.Writer, ready chan<- string) int {
	eff, err := schema.Load(home)
	if err != nil {
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	}
	w := eff.Runtime.Web
	ln, err := net.Listen("tcp", w.Listen)
	if err != nil {
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	}
	h := web.New(web.Options{
		Home: home, Socket: server.SocketPath(home),
		Build: resolveVersion(version, debug.ReadBuildInfo), Clock: clk, Targets: func() []peek.Target { return webTargets(home) },
	})
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	if ready != nil {
		ready <- ln.Addr().String()
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // real-clock: bounded shutdown of a real http server
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	}
	return 0
}

// webTargets are the keeper's declared services, re-read on every request so
// a config change shows without restarting the web process. A config that
// does not load yields none: peek.Discover still lists the service directories.
func webTargets(home string) []peek.Target {
	all, err := keepercmd.Services(home)
	if err != nil {
		return nil
	}
	var out []peek.Target
	for name, s := range all {
		out = append(out, peek.Target{Name: name, Dir: s.Dir, Way: string(s.Way), Project: s.Repo})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// resolveVersion is the build identity shown by the web: the stamped version
// (-ldflags -X main.version), else the git revision the toolchain recorded in
// the binary (with -dirty when the tree was modified), else "dev".
func resolveVersion(stamped string, read func() (*debug.BuildInfo, bool)) string {
	if stamped != "dev" {
		return stamped
	}
	bi, ok := read()
	if !ok || bi == nil {
		return stamped
	}
	var rev, dirty string
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if rev == "" {
		return stamped
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	return rev + dirty
}
