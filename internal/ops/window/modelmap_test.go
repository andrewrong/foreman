package window

import (
	"slices"
	"strings"
	"testing"
)

// test:model-map-reaches-windows (D-582): the alias mapping of runtime.toml
// [models] is in the environment of the dev window and of a requirement
// window; the latter's safehouse gets the names in --env-pass, or the
// sandbox would drop them. The subagent alias stays "sonnet" so it follows the map.
func TestModelMapReachesWindows(t *testing.T) {
	const opus, sonnet = "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL"
	r := newRig(t)
	r.modelEnv = map[string]string{opus: "claude-opus-5-6", sonnet: "claude-sonnet-5-6"}

	r.ok("add", "main")
	r.ok("_exec", "main")
	for _, want := range []string{opus + "=claude-opus-5-6", sonnet + "=claude-sonnet-5-6"} {
		if !slices.Contains(r.env, want) {
			t.Errorf("the dev window lacks %s: %q", want, r.env)
		}
	}
	if s := r.settings(); s.Env["CLAUDE_CODE_SUBAGENT_MODEL"] != "sonnet" {
		t.Errorf("the subagent model must stay the alias sonnet: %+v", s)
	}

	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	for _, want := range []string{opus + "=claude-opus-5-6", sonnet + "=claude-sonnet-5-6"} {
		if !slices.Contains(r.env, want) {
			t.Errorf("the requirement window lacks %s: %q", want, r.env)
		}
	}
	pass := strings.Split(r.prefixed("--env-pass="), ",")
	if !slices.Contains(pass, opus) || !slices.Contains(pass, sonnet) {
		t.Errorf("--env-pass %q lacks the model variables", pass)
	}

	r.modelEnv = nil
	r.ok("_exec", "p0-req")
	for _, kv := range r.env {
		if strings.HasPrefix(kv, "ANTHROPIC_DEFAULT_") {
			t.Errorf("no [models] must set no variable: %s", kv)
		}
	}
}
