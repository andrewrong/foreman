package services

import (
	"os"
	"path/filepath"
	"testing"
)

const twoServices = `
[services.scheduler]
way = "host"
repo = "acme/demo"
build = ["make", "build"]
artifacts = ["bin/scheduler"]
run = ["./bin/scheduler"]
deploy = "auto"
deploy_paths = ["scheduler/"]

[services.serve]
way = "host"
repo = "acme/demo"
build = ["make", "build"]
artifacts = ["bin/serve"]
run = ["./bin/serve"]
deploy = "auto"
deploy_paths = ["serve/"]
`

// test:live-tracks-every-service-of-a-repo (D-415): a repo that runs two
// services is served by both, and a merge that touches only the second one's
// paths needs a deploy (the requirement stays pending, never "live" with no
// deploy); only a merge that touches no service path needs none. The live
// tracker asks exactly these two questions of the real services.toml.
func TestLiveTracksEveryServiceOfARepo(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, "services.toml")
	if err := os.WriteFile(p, []byte(twoServices), 0o600); err != nil {
		t.Fatal(err)
	}
	all, err := Load(home, p)
	if err != nil {
		t.Fatal(err)
	}
	of := ForRepo(all, "acme/demo")
	if len(of) != 2 || of[0].Name != "scheduler" || of[1].Name != "serve" {
		t.Fatalf("services of the repo: %v", of)
	}
	if len(ForRepo(all, "acme/other")) != 0 {
		t.Fatal("a repo with no service has services")
	}
	for files, want := range map[string]bool{"serve/main.go": true, "scheduler/main.go": true, "tools/x.sh": false} {
		if got := AnyAffected(of, []string{files}); got != want {
			t.Errorf("AnyAffected(%s) = %v, want %v", files, got, want)
		}
	}
}
