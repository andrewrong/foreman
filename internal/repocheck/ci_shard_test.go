package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCiShardIsolatesHeavyPackages is D-520: internal/app and internal/app/e2e are the two heaviest
// packages; run in one shard they compete for the runner's cores and both approach the C-06 limit
// (run 50263397935: 192s and 172s against 77s and 64s apart). Every package must land in exactly
// one of the shards the workflow matrix names, and those two must not share one.
func TestCiShardIsolatesHeavyPackages(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	wf, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`shard: \[([^\]]+)\]`).FindStringSubmatch(string(wf))
	if m == nil {
		t.Fatal("no shard matrix in .github/workflows/test.yml")
	}
	owner := map[string]string{}
	for _, shard := range strings.Split(m[1], ",") {
		shard = strings.TrimSpace(shard)
		cmd := exec.Command("bash", filepath.Join(root, "tools", "ci", "shard-packages.sh"), shard)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("shard %s: %v", shard, err)
		}
		for _, pkg := range strings.Fields(string(out)) {
			if prev, dup := owner[pkg]; dup {
				t.Errorf("%s is in shards %s and %s", pkg, prev, shard)
			}
			owner[pkg] = shard
		}
	}
	mod := "github.com/andrewrong/foreman/"
	app, e2e := owner[mod+"internal/app"], owner[mod+"internal/app/e2e"]
	if app == "" || e2e == "" {
		t.Fatalf("internal/app in shard %q, internal/app/e2e in shard %q: both must be tested", app, e2e)
	}
	if app == e2e {
		t.Errorf("internal/app and internal/app/e2e both run in shard %q", app)
	}
	for pkg, shard := range owner {
		if shard == app && pkg != mod+"internal/app" && strings.Contains(pkg, "/e2e") {
			t.Errorf("%s shares shard %q with internal/app (run 50700472632: 180.7s with bpsession beside it)", pkg, shard)
		}
	}
}
