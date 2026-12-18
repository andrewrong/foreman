package services

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// DefaultTailnetTool is the tool name used when [services.<name>.tailnet] sets
// none: found on the keeper's PATH.
const DefaultTailnetTool = "tailnet-serve"

// Tailnet is the optional [services.<name>.tailnet] table (D-511): keeper
// registers the service's port with the external tailnet-serve tool after a
// deploy and keeps the mapping up. Off unless On is set. Proto is https or http
// (default https), Port defaults to the port of the health URL, and Tool is the
// tailnet-serve binary (default DefaultTailnetTool).
type Tailnet struct {
	On    bool   `toml:"on"`
	Proto string `toml:"proto"`
	Port  int    `toml:"port"`
	Tool  string `toml:"tool"`
}

// finishTailnet validates the table and fills its defaults.
func (s *Service) finishTailnet() error {
	t := &s.Tailnet
	var errs []error
	if t.Proto == "" {
		t.Proto = "https"
	}
	if t.Proto != "https" && t.Proto != "http" {
		errs = append(errs, fmt.Errorf("tailnet.proto %q is not https or http", t.Proto))
	}
	if t.Tool == "" {
		t.Tool = DefaultTailnetTool
	}
	if t.Port == 0 && t.On {
		if u, err := url.Parse(s.Health); err == nil && u.Port() != "" {
			t.Port, _ = strconv.Atoi(u.Port())
		} else {
			errs = append(errs, errors.New("tailnet.port is not set and the service has no health URL to take it from"))
		}
	}
	if t.Port < 0 || t.Port > 65535 {
		errs = append(errs, fmt.Errorf("tailnet.port %d is not a port", t.Port))
	}
	return errors.Join(errs...)
}
