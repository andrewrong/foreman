package schema

import (
	"os"
	"path/filepath"
	"testing"
)

// D-490: web.listen defaults to loopback port 27741 and is the only web key;
// a non-loopback listen is refused; the dropped allowed_logins and host keys
// are unknown keys now.
func TestWebConfig(t *testing.T) {
	w := Defaults().Runtime.Web
	if w.Listen != "127.0.0.1:27741" {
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
	if err := set("\n[web]\nlisten = \"127.0.0.1:28000\"\n"); err != nil {
		t.Fatalf("valid web section: %v", err)
	}
	e, _ := Load(home)
	if e.Runtime.Web.Listen != "127.0.0.1:28000" {
		t.Fatalf("from the file: %+v", e.Runtime.Web)
	}
	for name, body := range map[string]string{
		"all interfaces":     "\n[web]\nlisten = \"0.0.0.0:27741\"\n",
		"tailnet address":    "\n[web]\nlisten = \"100.64." + "0.1:27741\"\n",
		"logins key is gone": "\n[web]\nallowed_logins = [\"a\"]\n",
		"host key is gone":   "\n[web]\nhost = \"mac.example.ts.net\"\n",
	} {
		if err := set(body); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
