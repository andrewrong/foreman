package services

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/BurntSushi/toml"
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

// tailnetOnly reports whether the services.toml entry n holds nothing but a
// tailnet table: the form that overrides a built-in service (D-511).
func tailnetOnly(md toml.MetaData, n string) bool {
	has := false
	for _, k := range md.Keys() {
		if len(k) < 3 || k[0] != "services" || k[1] != n {
			continue
		}
		if k[2] != "tailnet" {
			return false
		}
		has = true
	}
	return has
}

// toolDefined reports whether the entry n sets its own tailnet tool.
func toolDefined(md toml.MetaData, n string) bool {
	return md.IsDefined("services", n, "tailnet", "tool")
}

// mergeTailnet is base with each key that entry n sets in the file replaced.
func mergeTailnet(md toml.MetaData, n string, base, set Tailnet) Tailnet {
	if md.IsDefined("services", n, "tailnet", "on") {
		base.On = set.On
	}
	if md.IsDefined("services", n, "tailnet", "proto") {
		base.Proto = set.Proto
	}
	if md.IsDefined("services", n, "tailnet", "port") {
		base.Port = set.Port
	}
	if toolDefined(md, n) {
		base.Tool = set.Tool
	}
	return base
}
