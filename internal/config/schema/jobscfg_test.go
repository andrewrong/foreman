package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D-693: [[jobs]] in runtime.toml lists the scheduled jobs; none by default.
// test:scheduled-jobs-config
func TestScheduledJobsConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	e, err := Load(home)
	if err != nil || len(e.Runtime.Jobs) != 0 {
		t.Fatalf("defaults: %+v, %v", e.Runtime.Jobs, err)
	}
	p := filepath.Join(home, Dir, RuntimeFile)
	b, _ := os.ReadFile(p)
	write := func(body string) {
		if err := os.WriteFile(p, []byte(string(b)+body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[[jobs]]\nname = \"backup\"\nprogram = \"/srv/backup.sh\"\nargs = [\"-v\"]\nat = \"11:00\"\nweekday = \"sunday\"\ntimeout = \"2h\"\nenv = { KEEP = \"2\" }")
	e, err = Load(home)
	if err != nil || len(e.Runtime.Jobs) != 1 {
		t.Fatalf("from the file: %+v, %v", e.Runtime.Jobs, err)
	}
	if j := e.Runtime.Jobs[0]; j.Name != "backup" || j.Program != "/srv/backup.sh" || j.Args[0] != "-v" || j.At != "11:00" ||
		j.Weekday != "sunday" || j.Timeout.D() != 2*time.Hour || j.Env["KEEP"] != "2" {
		t.Errorf("job = %+v", j)
	}
	ok := "name = \"a\"\nprogram = \"/p\"\nat = \"11:00\"\n"
	for _, bad := range []string{
		"program = \"/p\"\nat = \"11:00\"", // no name
		"name = \"../a\"\nprogram = \"/p\"\nat = \"11:00\"",
		"name = \"a\"\nprogram = \"rel.sh\"\nat = \"11:00\"",
		"name = \"a\"\nprogram = \"/p\"\nat = \"24:00\"",
		"name = \"a\"\nprogram = \"/p\"",
		ok + "weekday = \"Sun\"",
		ok + "timeout = \"25h\"",
		ok + "timeout = \"-1m\"",
		ok + "env = { \"A=B\" = \"x\" }",
		ok + "[[jobs]]\n" + ok, // the same name twice
	} {
		write("[[jobs]]\n" + bad)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "jobs") {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}
