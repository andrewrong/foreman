package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
)

const (
	httpTimeout  = 10 * time.Second
	httpBodyMax  = 1 << 20
	maxRedirects = 5
)

// httpTarget resolves a name to a URL: a keeper health URL or an http_allow
// entry (PR-9).
func (b *Broker) httpTarget(p *schema.Project, r Request) (string, bool) {
	if u, ok := b.Health(r.Project)[r.Target]; ok && r.Target != "" {
		return u, true
	}
	for _, h := range p.Prod.HTTPAllow {
		if h.Name == r.Target && r.Target != "" {
			return h.URL, true
		}
	}
	return "", false
}

func loopback(u *url.URL) bool {
	h := u.Hostname()
	return h == "127.0.0.1" || h == "localhost"
}

// http does one GET of a named loopback URL, following redirects only within
// the same host:port.
func (b *Broker) http(ctx context.Context, p *schema.Project, r Request) (outcome, error) {
	raw, ok := b.httpTarget(p, r)
	if !ok {
		return outcome{}, &Denied{"unknown-http", "not a known http name: " + r.Target}
	}
	u, err := url.Parse(raw)
	if err != nil || !loopback(u) {
		return outcome{}, &Denied{"non-loopback", "the target is not a loopback address"}
	}
	client := &http.Client{
		Timeout:   httpTimeout,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			if req.URL.Host != u.Host {
				return errors.New("redirect to another host or port was not followed")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return outcome{}, errors.New("invalid url")
	}
	resp, err := client.Do(req)
	if err != nil {
		return outcome{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, httpBodyMax))
	if err != nil {
		return outcome{}, errors.New("reading the response failed")
	}
	lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
	out := outcome{access: "-", digest: "GET " + r.Target}
	if n := linesMax(p); len(lines) > n {
		lines, out.trunc = lines[:n], true
	}
	out.rows = len(lines)
	out.text = fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, strings.Join(lines, "\n"))
	if out.trunc {
		out.text += "\n... truncated"
	}
	return out, nil
}
