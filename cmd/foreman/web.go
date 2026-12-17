package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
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
// keeper supervises it; tailscale serve proxies the tailnet to web.listen.
func runWeb(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: foreman web")
		return 2
	}
	home, err := foremanHome()
	if err != nil {
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveWeb(ctx, home, stderr, nil)
}

// serveWeb serves until ctx ends. ready, when non-nil, receives the address
// once the listener is up. It refuses to start without web.allowed_logins and
// web.host: the page must never be served to an unnamed audience.
func serveWeb(ctx context.Context, home string, stderr io.Writer, ready chan<- string) int {
	eff, err := schema.Load(home)
	if err != nil {
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	}
	w := eff.Runtime.Web
	if len(w.AllowedLogins) == 0 {
		fmt.Fprintln(stderr, "foreman web: web.allowed_logins is empty; refusing to start")
		return 1
	}
	if w.Host == "" {
		fmt.Fprintln(stderr, "foreman web: web.host is empty; refusing to start")
		return 1
	}
	ln, err := net.Listen("tcp", w.Listen)
	if err != nil {
		fmt.Fprintf(stderr, "foreman web: %v\n", err)
		return 1
	}
	h := web.New(web.Options{
		Home: home, Socket: server.SocketPath(home), Host: w.Host, AllowedLogins: w.AllowedLogins,
		Build: version, Clock: clock.Real(), Targets: func() []peek.Target { return webTargets(home) },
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
	all, err := loadKeeperServices(home)
	if err != nil {
		return nil
	}
	var out []peek.Target
	for name, s := range all {
		out = append(out, peek.Target{Name: name, Dir: s.Dir})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
