package tools

import (
	"bytes"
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
	httpFileMax  = 16 << 20 // body cap when the caller writes to a file (D-448)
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
	if r.Path != "" {
		if u, err = underBase(u, r.Path); err != nil {
			return outcome{digest: "GET " + r.Target + " " + r.Path}, &Denied{"bad-path", err.Error()}
		}
		raw = u.String()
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
	limit := httpBodyMax
	if r.ToFile {
		limit = httpFileMax
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return outcome{}, errors.New("reading the response failed")
	}
	bytesCut := len(body) > limit
	if bytesCut {
		body = body[:limit]
	}
	if r.ToFile {
		return fileOutcome(r, resp, body, bytesCut), nil
	}
	lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
	out := outcome{access: "-", digest: "GET " + r.Target, trunc: bytesCut}
	if r.Path != "" {
		out.digest += " " + r.Path
	}
	if n := linesMax(p); len(lines) > n {
		lines, out.trunc = lines[:n], true
	}
	out.rows = len(lines)
	out.text = fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, strings.Join(lines, "\n"))
	if out.trunc || bytesCut {
		out.trunc = true
		out.text += "\n... truncated"
	}
	return out, nil
}

// fileOutcome answers a file-output request: the whole body (no line cap),
// and an audit row that notes --out and the byte count, not the content (D-448).
func fileOutcome(r Request, resp *http.Response, body []byte, cut bool) outcome {
	digest := "GET " + r.Target
	if r.Path != "" {
		digest += " " + r.Path
	}
	digest += fmt.Sprintf(" --out %dB", len(body))
	return outcome{access: "-", digest: digest, trunc: cut, rows: bytes.Count(body, []byte("\n")),
		text: FormatFileReply(FileReply{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Truncated: cut, Body: body})}
}

// underBase puts path (with its query) on the scheme, host and port of base
// and refuses anything that could name another host or climb out of the
// service's path space (D-444).
func underBase(base *url.URL, path string) (*url.URL, error) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, errors.New("the path must start with a single /")
	}
	for _, c := range path {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return nil, errors.New("the path has a control or backslash character")
		}
	}
	rel, err := url.Parse(path)
	if err != nil || rel.Scheme != "" || rel.Host != "" || rel.User != nil {
		return nil, errors.New("the path must not carry a scheme or host")
	}
	for _, seg := range strings.Split(rel.Path, "/") {
		if seg == ".." {
			return nil, errors.New("the path must not contain ..")
		}
	}
	out := *base
	out.Path, out.RawPath, out.RawQuery, out.Fragment = rel.Path, rel.RawPath, rel.RawQuery, ""
	return &out, nil
}
