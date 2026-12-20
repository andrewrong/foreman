package toolwire

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
)

type fakeWatch struct{ st toolmise.Status }

func (w fakeWatch) Status() toolmise.Status { return w.st }

type viewEnv struct {
	clk   clock.Clock
	store *toolver.Store
}

func newViewEnv(t *testing.T) *viewEnv {
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	return &viewEnv{clk: clk, store: toolver.NewStore(openStores(t, clk).Global, clk)}
}

func newViews(e *viewEnv, w fakeWatch, steps ...Step) *Views {
	return &Views{Store: e.store, Watch: w, Runner: NewRunner(e.clk, steps)}
}

// test:toolwire-list (D-559): the list shows every tool with version, previous
// version and seen time, and an available upgrade with its first-seen time.
func TestToolwireList(t *testing.T) {
	e := newViewEnv(t)
	for _, tv := range [][2]string{{"go", "1.26.10"}, {"go", "1.27.2"}, {"node", "26.1.0"}} {
		if err := e.store.Set(tv[0], tv[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.NoteAvailable("go", "1.28.0"); err != nil {
		t.Fatal(err)
	}
	out, err := newViews(e, fakeWatch{}).List()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go", "1.27.2", "1.26.10", "2026-12-19 08:00", "node", "26.1.0", "python", "未设置",
		"有新版 1.28.0", "未升级"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "\n"); n < 9+2 {
		t.Errorf("list has %d lines, want every tool and the available line:\n%s", n, out)
	}
}

// test:toolwire-set (D-559): a manual set writes the table and says how it
// relates to detection; an unknown tool or a bad version is an error naming it
// and writes nothing.
func TestToolwireSet(t *testing.T) {
	e := newViewEnv(t)
	v := newViews(e, fakeWatch{})
	msg, err := v.Command(context.Background(), "set", "go", "1.27.9")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "go") || !strings.Contains(msg, "1.27.9") {
		t.Errorf("reply %q", msg)
	}
	if got, _ := e.store.Get("go"); got != "1.27.9" {
		t.Fatalf("table has %q", got)
	}
	_, err = v.Command(context.Background(), "set", "ruby", "3.4.0")
	if err == nil || !strings.Contains(err.Error(), "ruby") || !strings.Contains(err.Error(), "go") {
		t.Errorf("unknown tool error %v does not name it and the valid ones", err)
	}
	_, err = v.Command(context.Background(), "set", "node", "latest; rm")
	if err == nil || !strings.Contains(err.Error(), "latest; rm") {
		t.Errorf("bad version error %v", err)
	}
	if got, _ := e.store.Get("node"); got != "" {
		t.Fatalf("a bad set wrote %q", got)
	}
	if _, err := v.Command(context.Background(), "frob", "", ""); err == nil {
		t.Error("unknown operation accepted")
	}
}

// test:toolwire-status-line (D-559): one Chinese line with the table state and
// the last failed detection or install.
func TestToolwireStatusLine(t *testing.T) {
	e := newViewEnv(t)
	e.store.Set("go", "1.27.2")
	w := fakeWatch{st: toolmise.Status{CheckedAt: time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)}}
	bad := Step{Name: "planner", Run: func(context.Context) error { return errors.New("read mise.toml of a: boom") }}
	v := newViews(e, w, bad)
	line := v.StatusLine()
	if strings.Contains(line, "\n") || !strings.Contains(line, "工具版本") || !strings.Contains(line, "1/9") || !strings.Contains(line, "2026-12-19 07:00") || !strings.Contains(line, "无失败") {
		t.Errorf("clean line %q", line)
	}
	w.st.Failing = []string{"go 1.27.6: install go@1.27.6: network down"}
	v.Watch = w
	v.Runner.Start(context.Background())
	v.Runner.Wait()
	line = v.StatusLine()
	if strings.Contains(line, "\n") || !strings.Contains(line, "network down") || !strings.Contains(line, "boom") || strings.Contains(line, "无失败") {
		t.Errorf("failing line %q", line)
	}
}
