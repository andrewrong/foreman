package schema

import (
	"os"
	"path/filepath"
	"testing"
)

// D-490: web.listen defaults to loopback port 27741; allowed_logins and host
// are owner-supplied (empty by default: foreman web refuses to start without
// them, the config itself stays valid); a non-loopback listen is refused.
func TestWebConfig(t *testing.T) {
	w := Defaults().Runtime.Web
	if w.Listen != "127.0.0.1:27741" || len(w.AllowedLogins) != 0 || w.Host != "" {
		t.Fatalf("defaults = %+v", w)
	}
	home := t.TempDir()
	writeOwner(t, home, nil)
	runtimePath := filepath.Join(home, Dir, RuntimeFile)
	base, err := os.ReadFile(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	set := func(body string) error {
		if err := os.WriteFile(runtimePath, append(append([]byte{}, base...), []byte(body)...), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(home)
		return err
	}
	if err := set("\n[web]\nlisten = \"127.0.0.1:28000\"\nallowed_logins = [\"owner@example.com\"]\nhost = \"mac.example.ts.net\"\n"); err != nil {
		t.Fatalf("valid web section: %v", err)
	}
	e, _ := Load(home)
	if e.Runtime.Web.Listen != "127.0.0.1:28000" || len(e.Runtime.Web.AllowedLogins) != 1 || e.Runtime.Web.Host != "mac.example.ts.net" {
		t.Fatalf("from the file: %+v", e.Runtime.Web)
	}
	for name, body := range map[string]string{
		"all interfaces":     "\n[web]\nlisten = \"0.0.0.0:27741\"\n",
		"tailnet address":    "\n[web]\nlisten = \"100.64." + "0.1:27741\"\n",
		"empty login":        "\n[web]\nallowed_logins = [\"\"]\n",
		"host with a scheme": "\n[web]\nhost = \"https://mac.example.ts.net\"\n",
		"host with a path":   "\n[web]\nhost = \"mac.example.ts.net/x\"\n",
	} {
		if err := set(body); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
