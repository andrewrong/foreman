package shipcmd_test

import (
	"context"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/shipcmd"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:ship-cosourced-selection (D-498): ship deploys and verifies the services
// built from the same repository and ref as foreman: foreman itself first, the
// others by name; a service of another repository or ref, and an external one,
// is left out. A service without a ref follows its project's default branch.
func TestShipCosourcedSelection(t *testing.T) {
	const repo = "acme/foreman"
	self := &services.Service{Name: "foreman", Repo: repo, Ref: "dev/v1"}
	all := map[string]*services.Service{
		"foreman":     self,
		"foreman-web": {Name: "foreman-web", Repo: repo, Ref: "dev/v1"},
		"override":    {Name: "override", Repo: repo}, // services.toml: no ref, follows default_branch
		"other-ref":   {Name: "other-ref", Repo: repo, Ref: "main"},
		"other-repo":  {Name: "other-repo", Repo: "acme/other", Ref: "dev/v1"},
	}
	eff := &schema.Effective{Projects: map[string]schema.Project{
		"foreman": {GitHubRepo: repo, DefaultBranch: "dev/v1"},
		"other":   {GitHubRepo: "acme/other", DefaultBranch: "main"},
	}}
	var got []string
	for _, s := range shipcmd.Cosourced(all, eff, self) {
		got = append(got, s.Name)
	}
	if want := "foreman,foreman-web,override"; strings.Join(got, ",") != want {
		t.Errorf("co-sourced = %v, want %s", got, want)
	}
}

// test:ship-cosourced-current-per-service (D-498): the keeper side reports each
// service's live version and health separately, so a web service still on the
// old release is visible next to a daemon that switched.
func TestShipCosourcedCurrentPerService(t *testing.T) {
	home := clitest.ShortHome(t)
	mk := func(name string, rel string) *services.Service {
		s := &services.Service{Name: name, Dir: filepath.Join(home, name)}
		testkit.Mkdir(t, filepath.Join(s.Dir, "releases", rel))
		if err := os.Symlink(filepath.Join("releases", rel), filepath.Join(s.Dir, "current")); err != nil {
			t.Fatal(err)
		}
		return s
	}
	d := shipcmd.NewDeployer(home, []*services.Service{mk("foreman", "newnewnew"), mk("foreman-web", "oldoldold")})
	cur, err := d.Current(context.Background())
	if err != nil || len(cur) != 2 {
		t.Fatalf("Current = %+v, %v", cur, err)
	}
	if cur[0].Service != "foreman" || cur[0].SHA != "newnewnew" || cur[1].Service != "foreman-web" || cur[1].SHA != "oldoldold" {
		t.Errorf("Current = %+v", cur)
	}
	if cur[1].Healthy || !strings.Contains(cur[1].Detail, "health") {
		t.Errorf("a service without a health endpoint must not be healthy: %+v", cur[1])
	}
}
