package recover

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func ciFile(setup string) string {
	return "on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n" + setup + "      - run: go test ./...\n"
}

// test:onboarding-go-setup-advice (D-352), from Check to the OB-20 item of the
// owner's report: a pinned go-version that differs from go.mod's requirement and
// an explicit cache: false warn (naming file, job, step and the fix); a
// go-version-file, a matching literal, a missing cache key and a workflow
// without setup-go pass; neither ever blocks the project.
func TestOnboardingGoSetupAdvice(t *testing.T) {
	const goMod = "module x\n\ngo 1.26.0\n\ntoolchain go1.26.11\n"
	const head = "      - uses: actions/setup-go@v5\n        with:\n"
	cases := []struct {
		name, setup, mod string
		status           string
		want             []string
	}{
		{"mismatched literal", head + "          go-version: '1.26.10'\n", goMod, ObWarn,
			[]string{"ci.yml", "test", "actions/setup-go", "1.26.10", "go1.26.11", "go-version-file: go.mod"}},
		{"go-version-file", head + "          go-version-file: go.mod\n", goMod, ObPass, nil},
		{"matching literal", head + "          go-version: '1.26.11'\n", goMod, ObPass, nil},
		{"minor-only literal covering the requirement", head + "          go-version: '1.26'\n", goMod, ObPass, nil},
		{"go directive only", head + "          go-version: '1.25.3'\n", "module x\n\ngo 1.26.1\n", ObWarn, []string{"1.25.3", "1.26.1"}},
		{"cache false", head + "          go-version-file: go.mod\n          cache: false\n", goMod, ObWarn,
			[]string{"ci.yml", "test", "cache: false", "删除"}},
		{"cache absent", head + "          go-version-file: go.mod\n", goMod, ObPass, nil},
		{"expression is not a literal", head + "          go-version: ${{ matrix.go }}\n", goMod, ObPass, nil},
		{"no setup-go", "", goMod, ObPass, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			clk := clock.NewFake(time.Unix(1_800_000_000, 0))
			stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clk)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { stores.Close() })
			o := &Onboarding{DB: stores.Global, Clock: clk}
			dir := t.TempDir()
			res, err := o.Check(ctx, ObTarget{Project: "p", Tracking: true, GlobalTerms: filepath.Join(dir, "g.txt"), ProjectTerms: filepath.Join(dir, "p.txt"),
				Workflows: func(context.Context) (map[string]string, error) {
					return map[string]string{"ci.yml": ciFile(c.setup), "scan.yml": "on: push\njobs:\n  s:\n    steps:\n      - run: gitleaks detect\n"}, nil
				},
				GoMod: func(context.Context) (string, error) { return c.mod, nil }})
			if err != nil {
				t.Fatal(err)
			}
			var got ObResult
			for _, r := range res {
				if r.ID == "OB-20" {
					got = r
				}
			}
			if got.Status != c.status {
				t.Fatalf("OB-20 status %q, want %q: %+v", got.Status, c.status, got)
			}
			for _, w := range c.want {
				if !strings.Contains(got.Detail, w) {
					t.Errorf("detail lacks %q: %s", w, got.Detail)
				}
			}
			if !strings.Contains(o.Report("p"), "OB-20") {
				t.Errorf("the owner's report must carry OB-20:\n%s", o.Report("p"))
			}
			if !o.Served("p") {
				t.Error("a go setup advice must never block the project")
			}
		})
	}
}
