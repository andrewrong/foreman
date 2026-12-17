package client

import (
	"bytes"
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
	return do(ctx, socket, http.MethodGet, path, nil)
}

// Post is a POST of a JSON body to path on the daemon's Unix socket, for the
// few operations foreman web may ask of the daemon (D-506). Like Get it returns
// the daemon's status and body as they are: a refusal is not an error.
func Post(ctx context.Context, socket, path string, body []byte) (status int, reply []byte, err error) {
	return do(ctx, socket, http.MethodPost, path, body)
}

func do(ctx context.Context, socket, method, path string, payload []byte) (status int, body []byte, err error) {
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	defer hc.CloseIdleConnections()
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://foreman"+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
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
