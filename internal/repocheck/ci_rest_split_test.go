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

// TestCiShardShipcmdAlone (D-737): beside the other packages of "rest" the ship
// command tests took 152 to 232s, over the 180s of C-06 (run 53243502093).
func TestCiShardShipcmdAlone(t *testing.T) {
	t.Parallel()
	owner := shardOwners(t, repoRoot(t))
	const pkg = "github.com/andrewrong/foreman/internal/cli/shipcmd"
	if owner[pkg] == "" {
		t.Fatal("internal/cli/shipcmd is in no shard")
	}
	for other, shard := range owner {
		if other != pkg && shard == owner[pkg] {
			t.Errorf("%s shares shard %q with internal/cli/shipcmd", other, shard)
		}
	}
}
