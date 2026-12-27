package schema

import (
	"slices"
	"strings"
	"testing"
)

// D-650: the live services of a configuration are its API, foreman web and
// every prod http_allow URL.
func TestLoopbackAddrsOfLiveServices(t *testing.T) {
	eff := &Effective{Projects: map[string]Project{"demo": {Prod: Prod{HTTPAllow: []HTTPAllow{{Name: "api", URL: "http://127.0.0.1:19002/status"}}}}}}
	eff.Runtime.API.Listen, eff.Runtime.Web.Listen = "127.0.0.1:27740", "127.0.0.1:27741"
	want := []string{"127.0.0.1:27740", "127.0.0.1:27741", "http://127.0.0.1:19002/status"}
	if got := LoopbackAddrs(eff); !slices.Equal(got, want) {
		t.Errorf("LoopbackAddrs = %v, want %v", got, want)
	}
}

// D-652: sandbox.deny_loopback_ports names the live loopback ports keeper does
// not run; they are live addresses whether or not anything listens on them.
func TestConfigDenyLoopbackPorts(t *testing.T) {
	eff := &Effective{}
	eff.Runtime.Sandbox.DenyLoopbackPorts = []int{1, 65535}
	for _, want := range []string{"127.0.0.1:1", "127.0.0.1:65535"} {
		if got := LoopbackAddrs(eff); !slices.Contains(got, want) {
			t.Errorf("LoopbackAddrs = %v, lacks %s", got, want)
		}
	}
	// The partial file always lacks owner keys: only this key's errors count.
	if err := ValidateFile(RuntimeFile, []byte("[sandbox]\ndeny_loopback_ports = [1, 65535]\n")); err != nil && strings.Contains(err.Error(), "deny_loopback_ports") {
		t.Errorf("valid ports refused: %v", err)
	}
	for _, bad := range []string{"0", "65536", "-1"} {
		err := ValidateFile(RuntimeFile, []byte("[sandbox]\ndeny_loopback_ports = [15432, "+bad+"]\n"))
		if err == nil || !strings.Contains(err.Error(), "sandbox.deny_loopback_ports[1]") {
			t.Errorf("port %s: error %v, want one naming sandbox.deny_loopback_ports[1]", bad, err)
		}
	}
}
