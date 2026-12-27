package schema

import (
	"slices"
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
