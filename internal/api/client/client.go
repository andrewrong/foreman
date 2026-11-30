// Package client is the CLI side of the Unix socket API (D-095).
package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/migrate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Fetch asks the daemon listening on the socket at path for its status.
func Fetch(ctx context.Context, socket string) (server.Status, error) {
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://foreman"+server.StatusPath, nil)
	if err != nil {
		return server.Status{}, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return server.Status{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return server.Status{}, fmt.Errorf("daemon answered %s: %s", resp.Status, msg)
	}
	var st server.Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return server.Status{}, fmt.Errorf("decode status: %w", err)
	}
	return st, nil
}

// Offline builds the status without a daemon: the heartbeat file and, when it
// can be opened read-only, work.db. The daemon state is down; startup lines
// are unavailable (nothing persists them).
func Offline(ctx context.Context, home string, clk clock.Clock, loc *time.Location, alive func(pid int, start string) bool) server.Status {
	st := server.Status{Now: clk.Now(), Daemon: server.DaemonDown}
	if loc == nil {
		loc = time.Local
	}
	if hb, err := server.ReadHeartbeat(home); err == nil {
		st.HeartbeatAt = hb
	}
	db, err := sqlite.OpenReadOnly(filepath.Join(home, "db"), migrate.Work)
	if err != nil {
		st.DBUnavailable = err.Error()
		return st
	}
	defer db.Close()
	got, err := server.Collect(ctx, db, st.Now, loc)
	if err != nil {
		st.DBUnavailable = err.Error()
		return st
	}
	got.Daemon, got.HeartbeatAt = st.Daemon, st.HeartbeatAt
	got.ProbeSessions(alive)
	got.ProbeLaunch(home)
	return got
}

// Status is `foreman status`: ask the daemon, and when it does not answer
// fall back to Offline. It writes the rendered text to out.
func Status(ctx context.Context, home string, clk clock.Clock, loc *time.Location, alive func(pid int, start string) bool, out io.Writer) error {
	st, err := Fetch(ctx, server.SocketPath(home))
	if err != nil {
		st = Offline(ctx, home, clk, loc, alive)
	}
	_, err = io.WriteString(out, Render(st, loc))
	return err
}
