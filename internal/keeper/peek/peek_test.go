package peek

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// fixture builds <home>/services/svc with the given files.
func fixture(t *testing.T, files map[string]string) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = filepath.Join(home, "services", "svc")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, dir
}

func holdKeeperLock(t *testing.T, home string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(home, "run", "keeper.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
}

func read(home, dir string, probe func(int, string) string) Snapshot {
	r := Reader{Home: home, Probe: probe}
	return r.Read([]Target{{Name: "svc", Dir: dir}})
}

func live(int, string) string { return Live }
func dead(int, string) string { return Dead }

const (
	pidJSON  = `{"pid": 4242, "start_time": "2026-12-01T00:00:00Z"}`
	checksOK = `{"log":{},"disk":{}}`
)

func TestPeekStatusWithoutEvidenceIsUnknown(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]string
		keeper bool
		probe  func(int, string) string
		want   string
		pidSrc string
		chkSrc string
	}{
		{"nothing at all", map[string]string{}, true, live, Unknown, "missing", "missing"},
		{"live pid, no checks file", map[string]string{"run/pid.json": pidJSON}, true, live, Unknown, "live", "missing"},
		{"live pid, checks fine, keeper not running", map[string]string{"run/pid.json": pidJSON, "run/checks.json": checksOK}, false, live, Unknown, "live", "present"},
		{"pid unreadable", map[string]string{"run/pid.json": "{", "run/checks.json": checksOK}, true, live, Unknown, "unreadable", "present"},
		{"checks unreadable", map[string]string{"run/pid.json": pidJSON, "run/checks.json": "{"}, true, live, Unknown, "live", "unreadable"},
		{"live pid, checks fine, keeper running", map[string]string{"run/pid.json": pidJSON, "run/checks.json": checksOK}, true, live, OK, "live", "present"},
		{"dead pid", map[string]string{"run/pid.json": pidJSON, "run/checks.json": checksOK}, false, dead, Down, "dead", "present"},
		{"owner stopped", map[string]string{"run/pid.json": pidJSON, "run/stopped": ""}, true, dead, Stopped, "dead", "missing"},
		{"health bad", map[string]string{"run/pid.json": pidJSON, "run/checks.json": `{"health_bad":3}`}, true, live, Problem, "live", "present"},
		{"open problem", map[string]string{"run/pid.json": pidJSON, "run/checks.json": `{"problems":{"error_spike":{"since":"2026-12-16T10:00:00Z","detail":"errors up"}}}`}, true, live, Problem, "live", "present"},
		{"unavailable state", map[string]string{"run/pid.json": pidJSON, "run/checks.json": checksOK, "run/state.json": `{"reason":"health","since":"2026-12-16T10:00:00Z"}`}, true, live, Problem, "live", "present"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home, dir := fixture(t, c.files)
			if c.keeper {
				holdKeeperLock(t, home)
			}
			s := read(home, dir, c.probe)
			if len(s.Services) != 1 {
				t.Fatalf("services = %d", len(s.Services))
			}
			got := s.Services[0]
			if got.Status != c.want {
				t.Fatalf("status = %q, want %q", got.Status, c.want)
			}
			if got.Sources.Pid != c.pidSrc || got.Sources.Checks != c.chkSrc {
				t.Fatalf("sources = %+v, want pid %s checks %s", got.Sources, c.pidSrc, c.chkSrc)
			}
			if got.Problems == nil {
				t.Fatal("problems is nil: JSON would carry null")
			}
			wantKeeper := KeeperNotRunning
			if c.keeper {
				wantKeeper = KeeperRunning
			}
			if s.Keeper != wantKeeper {
				t.Fatalf("keeper = %q, want %q", s.Keeper, wantKeeper)
			}
		})
	}
}

func TestPeekProblemsAndDeploy(t *testing.T) {
	home, dir := fixture(t, map[string]string{
		"run/pid.json":    pidJSON,
		"run/checks.json": `{"health_bad":2,"problems":{"error_spike":{"since":"2026-12-16T10:00:00Z","detail":"errors up"},"disk":{"since":"2026-12-16T09:00:00Z","detail":"grows"}}}`,
		"run/state.json":  `{"reason":"health","since":"2026-12-16T10:05:00Z"}`,
		"deploy.jsonl": `{"time":"2026-12-15T08:00:00Z","service":"svc","from":"aaa","to":"bbb","result":"failed","detail":"build","seconds":4.5}` + "\n" +
			`{"time":"2026-12-16T08:00:00+08:00","service":"svc","from":"bbb","to":"ccc","result":"ok","seconds":12}` + "\n",
	})
	if err := os.MkdirAll(filepath.Join(dir, "releases", "ccc111"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "releases", "ccc111"), filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	holdKeeperLock(t, home)
	got := read(home, dir, live).Services[0]
	if got.HealthBad != 2 || len(got.Problems) != 2 || got.Problems[0].Key != "disk" || got.Problems[1].Key != "error_spike" {
		t.Fatalf("problems = %+v health_bad %d", got.Problems, got.HealthBad)
	}
	if got.Problems[1].Since != "2026-12-16T10:00:00Z" || got.Problems[1].Detail != "errors up" {
		t.Fatalf("problem = %+v", got.Problems[1])
	}
	if got.Unavailable == nil || got.Unavailable.Reason != "health" || got.Unavailable.Since != "2026-12-16T10:05:00Z" {
		t.Fatalf("unavailable = %+v", got.Unavailable)
	}
	if got.Version != "ccc111" {
		t.Fatalf("version = %q", got.Version)
	}
	d := got.LastDeploy
	if d == nil || d.Result != "ok" || d.To != "ccc" || d.Time != "2026-12-16T00:00:00Z" || d.Seconds != 12 {
		t.Fatalf("last deploy = %+v", d)
	}
	if got.Sources.Deploy != "present" {
		t.Fatalf("deploy source = %q", got.Sources.Deploy)
	}
}

func TestPeekLockProbe(t *testing.T) {
	home := t.TempDir()
	if got := KeeperState(home); got != KeeperNotRunning {
		t.Fatalf("no lock file: %q", got)
	}
	holdKeeperLock(t, home)
	if got := KeeperState(home); got != KeeperRunning {
		t.Fatalf("held lock: %q", got)
	}
}

func TestPeekDiscoverTargets(t *testing.T) {
	home := t.TempDir()
	for _, n := range []string{"b", "a"} {
		if err := os.MkdirAll(filepath.Join(home, "services", n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	custom := filepath.Join(home, "elsewhere")
	got := Discover(home, []Target{{Name: "a", Dir: custom}, {Name: "z", Dir: custom}})
	want := []Target{{Name: "a", Dir: custom}, {Name: "b", Dir: filepath.Join(home, "services", "b")}, {Name: "z", Dir: custom}}
	if len(got) != len(want) {
		t.Fatalf("targets = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("targets[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
