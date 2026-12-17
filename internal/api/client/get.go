package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// ErrUnreachable is Get's error when nothing answers on the socket (daemon
// down, socket file missing); an HTTP error status from a daemon that answers
// is not an error of Get.
var ErrUnreachable = errors.New("daemon socket unreachable")

// maxGetBody caps what Get reads from the daemon.
const maxGetBody = 8 << 20

// Get is a GET of path on the daemon's Unix socket for foreman web's
// passthrough (D-490): the daemon's status code and body come back as they
// are, so the web process duplicates none of the daemon's types.
func Get(ctx context.Context, socket, path string) (status int, body []byte, err error) {
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://foreman"+path, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxGetBody))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	return resp.StatusCode, body, nil
}
