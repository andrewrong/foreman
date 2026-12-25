package repocheck

import "testing"

// TestCiShardSplitsRest is D-627: the catch-all shard set the wall time of the
// whole run, so its two longest packages (GitHub, about 105s each under -race)
// no longer share a runner, with each other or with a heavier package.
func TestCiShardSplitsRest(t *testing.T) {
	t.Parallel()
	owner := shardOwners(t, repoRoot(t))
	const mod = "github.com/andrewrong/foreman/internal/"
	tools, blueprint := owner[mod+"prod/tools"], owner[mod+"pipeline/state/blueprint"]
	if tools == "" || blueprint == "" {
		t.Fatalf("prod/tools in shard %q, pipeline/state/blueprint in shard %q: both must be tested", tools, blueprint)
	}
	if tools == blueprint {
		t.Errorf("prod/tools and pipeline/state/blueprint both run in shard %q", tools)
	}
	for _, p := range []string{"app", "app/e2e"} {
		if s := owner[mod+p]; s == tools || s == blueprint {
			t.Errorf("internal/%s shares shard %q with a long package of the former rest shard", p, s)
		}
	}
}
