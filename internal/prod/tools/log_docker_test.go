package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
)

type dockerCall struct {
	name string
	args []string
}

// dockerWorld adds a docker-way service "web" (container "web-1") and a fake
// exec runner that records the call and answers with out/err.
func dockerWorld(t *testing.T, out string, err error) (*world, *[]dockerCall) {
	t.Helper()
	w := newWorld(t) // lines_max = 5
	w.proj.Services = append(w.proj.Services, schema.Service{Name: "web", Container: "web-1"})
	var calls []dockerCall
	w.b.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, dockerCall{name, append([]string(nil), args...)})
		return []byte(out), err
	}
	return w, &calls
}

// D-432: a container service is read with a fixed docker logs argv, bounded by
// a deadline; the lines come back newest-N with the truncated marker and one
// audit row.
func TestProdLogDockerTailCap(t *testing.T) {
	t.Parallel()
	var lines []string
	for i := 1; i <= 6; i++ {
		lines = append(lines, "line "+string(rune('0'+i)))
	}
	w, calls := dockerWorld(t, strings.Join(lines, "\n")+"\n", nil)
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %v", *calls)
	}
	c := (*calls)[0]
	if c.name != "docker" || strings.Join(c.args, " ") != "logs --tail 6 web-1" {
		t.Errorf("call = %+v, want docker logs --tail 6 web-1", c)
	}
	if strings.Contains(got, "line 1") || !strings.Contains(got, "line 2") || !strings.Contains(got, "line 6") || !strings.Contains(got, "truncated") {
		t.Errorf("output:\n%s", got)
	}
	if e := w.last(); e.Result != "ok" || e.Tool != "log" || e.Target != "web" || e.Rows != 5 || !e.Truncated {
		t.Errorf("audit = %+v", e)
	}
	// --tail below the cap goes to docker as is and is not marked truncated.
	*calls = nil
	got, err = w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann", Tail: 2})
	if err != nil || strings.Contains(got, "truncated") {
		t.Fatalf("tail 2: %q, %v", got, err)
	}
	if a := strings.Join((*calls)[0].args, " "); a != "logs --tail 2 web-1" {
		t.Errorf("args = %q", a)
	}
}

// D-432: --since goes to docker as an absolute UTC time read from the injected
// clock; --grep filters the fetched lines, with a larger fetch so the filter
// has something to match.
func TestProdLogDockerSinceGrep(t *testing.T) {
	t.Parallel()
	w, calls := dockerWorld(t, "ok one\nerror two\nok three\nerror four\n", nil)
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann", Since: "2h", Grep: "error"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "error two\nerror four" {
		t.Errorf("output = %q", got)
	}
	a := strings.Join((*calls)[0].args, " ")
	if !strings.Contains(a, "--since "+time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)+" web-1") || !strings.Contains(a, "--tail 5000") {
		t.Errorf("args = %q", a)
	}
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann", Grep: "("}); err == nil {
		t.Error("an invalid regex was accepted")
	}
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann", Since: "soon"}); err == nil {
		t.Error("a bad --since was accepted")
	}
}

// D-432: container output gets the same secret masking and leak notice as a
// file log.
func TestProdLogDockerRedacts(t *testing.T) {
	t.Parallel()
	tok := token()
	w, _ := dockerWorld(t, "boot\nauth "+tok+"\n", nil)
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, tok) || !strings.Contains(got, "[REDACTED:") || !strings.Contains(got, "boot") {
		t.Errorf("output = %q", got)
	}
	if e := w.last(); e.Redactions < 1 {
		t.Errorf("audit = %+v", e)
	}
	if len(w.noticeList()) != 1 {
		t.Errorf("notices = %v", w.noticeList())
	}
}

// D-432: a docker failure is an error (masked, audited), not an empty log; a
// file-log service is unaffected and never reaches docker.
func TestProdLogDockerFailure(t *testing.T) {
	t.Parallel()
	tok := token()
	w, calls := dockerWorld(t, "Error: No such container: web-1 "+tok, errors.New("exit status 1"))
	_, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann"})
	if err == nil || !strings.Contains(err.Error(), "No such container") || strings.Contains(err.Error(), tok) {
		t.Errorf("err = %v", err)
	}
	if e := w.last(); e.Result != "error" || e.Target != "web" {
		t.Errorf("audit = %+v", e)
	}
	*calls = nil
	w.writeLog("2026-12-08T11:00:00Z hello")
	if got, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"}); err != nil || !strings.Contains(got, "hello") || len(*calls) != 0 {
		t.Errorf("file service: %q, %v, docker calls %v", got, err, *calls)
	}
}

// D-432: a container name that docker could read as an option or that is not a
// plain name is refused before anything runs (defence behind the config check).
func TestProdLogDockerRefusesOddContainerName(t *testing.T) {
	t.Parallel()
	w, calls := dockerWorld(t, "x\n", nil)
	for _, name := range []string{"--privileged", "a b", "a;b", "$(id)"} {
		w.proj.Services[1].Container = name
		if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann"}); err == nil {
			t.Errorf("container %q accepted", name)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("docker ran: %v", *calls)
	}
}

// D-432: a docker call that outlives its time limit (read from the injected
// clock) is cancelled and reported as a timeout.
func TestProdLogDockerTimeout(t *testing.T) {
	t.Parallel()
	w, _ := dockerWorld(t, "", nil)
	w.b.Exec = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		w.clk.Advance(time.Minute)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	_, err := w.do(Request{Project: "demo", Tool: "log", Target: "web", As: "ann"})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v", err)
	}
	if e := w.last(); e.Result != "error" {
		t.Errorf("audit = %+v", e)
	}
}
