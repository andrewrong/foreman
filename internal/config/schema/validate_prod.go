package schema

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

func (c *checker) dsnFrom(k string, f DSNFrom) {
	if !filepath.IsAbs(f.Dir) || strings.ContainsRune(f.Dir, 0) {
		c.bad(k+".dir", "must be an absolute path")
	}
	if f.File == "" || strings.ContainsAny(f.File, "/\\\x00") || f.File == "." || f.File == ".." {
		c.bad(k+".file", "must be a file name inside dir")
	}
	if f.Key == "" || strings.ContainsAny(f.Key, "=\n\x00") {
		c.bad(k+".key", "required")
	}
}

// prod checks the prod limits and the extra http targets (PR-17, PR-9).
func (c *checker) prod(p *Project) {
	c.rangeInt("prod.lines_max", p.Prod.LinesMax, 1, 100000)
	if d := p.Prod.SQLTimeout.D(); d < time.Second || d > time.Hour {
		c.bad("prod.sql_timeout", "%s out of range [1s, 1h]", d)
	}
	svc := map[string]bool{}
	for _, s := range p.Services {
		svc[s.Name] = true
	}
	seen := map[string]bool{}
	for i, h := range p.Prod.HTTPAllow {
		k := fmt.Sprintf("prod.http_allow[%d]", i)
		switch {
		case !itemRE.MatchString(h.Name):
			c.bad(k+".name", "invalid name %q", h.Name)
		case svc[h.Name] || seen[h.Name]:
			c.bad(k+".name", "duplicates a service or another http_allow entry: %q", h.Name)
		}
		seen[h.Name] = true
		u, err := url.Parse(h.URL)
		if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
			c.bad(k+".url", "must be an http URL on 127.0.0.1 or localhost")
		}
	}
}
