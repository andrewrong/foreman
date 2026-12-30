package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// keeperLog writes lines to a log file of its own and returns the keeper entry
// that names it.
func (w *world) keeperLog(name string, lines ...string) KeeperLog {
	w.t.Helper()
	path := filepath.Join(w.t.TempDir(), name+".log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return KeeperLog{Name: name, Path: path}
}

// D-473: a service the project toml does not declare, or declares without a
// log_path, is read from keeper's log file; the cap, truncated marker and the
// audit row are the same as for a declared service; a name keeper does not
// give this project is still refused.
func TestProdLogFindsKeeperLogWithoutLogPath(t *testing.T) {
	t.Parallel()
	w := newWorld(t) // lines_max = 5
	var lines []string
	for i := 1; i <= 7; i++ {
		lines = append(lines, "2026-12-08T11:0"+string(rune('0'+i))+":00Z worker line "+string(rune('0'+i)))
	}
	w.keeper = map[string][]KeeperLog{
		"demo":  {w.keeperLog("worker", lines...), {Name: "billing", Path: filepath.Join(t.TempDir(), "absent.log")}},
		"other": {w.keeperLog("secret", "other project line")},
	}
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "worker", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "worker line 1") || !strings.Contains(got, "worker line 3") || !strings.Contains(got, "worker line 7") || !strings.Contains(got, "truncated") {
		t.Errorf("output:\n%s", got)
	}
	if e := w.last(); e.Result != "ok" || e.Tool != "log" || e.Target != "worker" || e.Rows != 5 || !e.Truncated || e.Caller != "window:ann" {
		t.Errorf("audit = %+v", e)
	}
	// --since reads keeper's file like a project one: the fake clock is 12:00.
	got, err = w.do(Request{Project: "demo", Tool: "log", Target: "worker", As: "ann", Since: "54m"})
	if err != nil || strings.Contains(got, "line 5") || !strings.Contains(got, "worker line 6") || !strings.Contains(got, "worker line 7") {
		t.Errorf("--since 54m = %q, %v", got, err)
	}
	// A declared service with no log_path falls back to keeper's file.
	w.proj.Services[0].LogPath = ""
	w.keeper["demo"] = append(w.keeper["demo"], w.keeperLog("api", "api line from keeper"))
	if got, err = w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"}); err != nil || !strings.Contains(got, "api line from keeper") {
		t.Errorf("declared without log_path = %q, %v", got, err)
	}
	for _, name := range []string{"secret", "nope", "../worker", ""} {
		if _, err := w.do(Request{Project: "demo", Tool: "log", Target: name, As: "ann"}); !isDenied(err, "unknown-service") {
			t.Errorf("service %q: err = %v, want denied unknown-service", name, err)
		}
	}
	// A file keeper never wrote is an error, not an empty log.
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "billing", As: "ann"}); err == nil || strings.Contains(err.Error(), "absent") {
		t.Errorf("missing log file: err = %v", err)
	}
}

// D-473: an explicit log_path of the project toml wins over keeper's file.
func TestProdLogProjectLogPathWins(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.writeLog("2026-12-08T11:00:00Z from the project toml")
	w.keeper = map[string][]KeeperLog{"demo": {w.keeperLog("api", "2026-12-08T11:00:00Z from keeper")}}
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"})
	if err != nil || !strings.Contains(got, "from the project toml") || strings.Contains(got, "from keeper") {
		t.Errorf("output = %q, %v", got, err)
	}
}

// D-473: external services have no project; they are reached as
// "foreman prod keeper log <name>", with the same audit row (project keeper),
// cap and masking; the pseudo-project has no databases and no declared services.
func TestProdLogReachesExternalService(t *testing.T) {
	t.Parallel()
	w := newWorld(t) // lines_max = 5
	w.keeper = map[string][]KeeperLog{"keeper": {w.keeperLog("ollama", "ollama up", "leak "+token(), "ollama ready")}}
	got, err := w.do(Request{Project: "keeper", Tool: "log", Target: "ollama", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "ollama ready") || strings.Contains(got, token()) || !strings.Contains(got, "[REDACTED") {
		t.Errorf("output not masked as required:\n%s", got)
	}
	es, err := w.aud.List(context.Background(), "keeper", time.Time{})
	if err != nil || len(es) != 1 || es[0].Tool != "log" || es[0].Target != "ollama" || es[0].Result != "ok" || es[0].Rows != 3 || es[0].Redactions != 1 {
		t.Errorf("audit = %+v, %v", es, err)
	}
	if _, err := w.do(Request{Project: "keeper", Tool: "log", Target: "api", As: "ann"}); !isDenied(err, "unknown-service") {
		t.Errorf("a service keeper does not run: err = %v", err)
	}
	if _, err := w.do(Request{Project: "keeper", Tool: "sql", Target: "app", Stmt: "select 1", As: "ann"}); !isDenied(err, "unknown-database") {
		t.Errorf("sql on the pseudo-project: err = %v", err)
	}
	if _, err := w.do(Request{Project: "ghost", Tool: "log", Target: "ollama", As: "ann"}); !isDenied(err, "unknown-project") {
		t.Errorf("unknown project: err = %v", err)
	}
	list, err := w.do(Request{Project: "keeper", Tool: "list", As: "ann"})
	if err != nil || !strings.Contains(list, "  ollama\n") {
		t.Errorf("list = %q, %v", list, err)
	}
}

// D-473: list shows the services keeper gives the project next to the declared
// ones, once each, and shows no file path.
func TestProdListShowsKeeperServices(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	k := w.keeperLog("worker", "x")
	w.keeper = map[string][]KeeperLog{"demo": {k, w.keeperLog("api", "y")}}
	got, err := w.do(Request{Project: "demo", Tool: "list", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "log services:\n  api\n  worker\ndatabases:") {
		t.Errorf("list:\n%s", got)
	}
	if strings.Contains(got, k.Path) || strings.Contains(got, ".log") {
		t.Errorf("list shows a log path:\n%s", got)
	}
	if e := w.last(); e.Rows != 1+1+4+0 { // api, worker, four databases, no http
		t.Errorf("audit rows = %d", e.Rows)
	}
}

// D-473: a keeper docker service has no log file; its container is found by
// the compose project label and read with docker logs. One container is read,
// none or several are an error that says what to do.
func TestProdLogKeeperDockerService(t *testing.T) {
	t.Parallel()
	w := newWorld(t) // lines_max = 5
	w.keeper = map[string][]KeeperLog{"demo": {{Name: "kavita", Docker: true}}}
	var calls []string
	ps := "kavita-app-1\n"
	w.b.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if args[0] == "ps" {
			return []byte(ps), nil
		}
		return []byte("kavita up\n"), nil
	}
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "kavita", As: "ann", Tail: 2})
	if err != nil || got != "kavita up" {
		t.Fatalf("got %q, %v", got, err)
	}
	want := []string{
		"docker ps -a --filter label=com.docker.compose.project=kavita --format {{.Names}}",
		"docker logs --tail 2 kavita-app-1",
	}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", calls, want)
	}
	for _, out := range []string{"", "a-1\nb-1\n"} {
		ps = out
		_, err := w.do(Request{Project: "demo", Tool: "log", Target: "kavita", As: "ann"})
		if err == nil || !strings.Contains(err.Error(), "container") {
			t.Errorf("ps %q: err = %v", out, err)
		}
	}
}
