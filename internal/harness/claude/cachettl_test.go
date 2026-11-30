package claude

import (
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:harness-cache-ttl-env (D-162): a role with a cache_ttl gets
// CLAUDE_CODE_PROMPT_CACHE_TTL in its session environment; a role without one
// gets no such variable, so the claude default stays.
func TestHarnessCacheTtlEnv(t *testing.T) {
	useFakeClaude(t)
	a, err := New(testLease(t), Config{ReadFile: files(promptFS()), CacheTTL: map[string]string{"reviewer": "5m"}})
	if err != nil {
		t.Fatal(err)
	}
	s := coderSpec()
	s.Role = api.RoleReviewer
	inv, err := a.BuildInvocation(s)
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.Env[CacheTTLEnv]; got != "5m" {
		t.Errorf("reviewer env %s = %q, want 5m", CacheTTLEnv, got)
	}
	s.Role = api.RoleCoder
	inv, err = a.BuildInvocation(s)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := inv.Env[CacheTTLEnv]; ok {
		t.Errorf("coder has no cache_ttl but env has %s=%q", CacheTTLEnv, v)
	}
}
