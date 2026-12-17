package main

import "testing"

// TestKeeperDeclaresWebService: with web.allowed_logins set the keeper
// supervises `foreman web` as a built-in service next to foreman itself, healthy
// at /healthz of web.listen and built with the same go build as foremand
// (D-490); without it there is no such service.
func TestKeeperDeclaresWebService(t *testing.T) {
	t.Parallel()
	home := keeperHome(t, "")
	all, err := loadKeeperServices(home)
	if err != nil {
		t.Fatal(err)
	}
	if all["foreman-web"] != nil {
		t.Fatalf("declared without web.allowed_logins: %+v", all["foreman-web"])
	}
	writeConfig(t, home, map[string]string{"runtime.toml": keeperRuntimeTOML +
		"[web]\nlisten = \"127.0.0.1:9124\"\nallowed_logins = [\"owner@example.com\"]\nhost = \"mac.example.ts.net\"\n"})
	all, err = loadKeeperServices(home)
	if err != nil {
		t.Fatal(err)
	}
	w, self := all["foreman-web"], all["foreman"]
	if w == nil || w.Health != "http://127.0.0.1:9124/healthz" || len(w.Run) != 2 || w.Run[1] != "web" || !w.ShareBuild ||
		len(w.Build) != len(self.Build) || w.Repo != self.Repo {
		t.Fatalf("web service: %+v", w)
	}
}
