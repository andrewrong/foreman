package toolwire

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// matrixRig is a real remote, a real mirror of it and a real checkout the
// owner works in; the page reads only the mirror.
type matrixRig struct {
	t            *testing.T
	ctx          context.Context
	g            *wsgit.Runner
	remote, work string
	m            *session.Mirror
}

func newMatrixRig(t *testing.T, clk *clock.Fake, root string, files map[string]string) *matrixRig {
	t.Helper()
	ctx := context.Background()
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clk,
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	r := &matrixRig{t: t, ctx: ctx, g: g, remote: filepath.Join(root, "remote.git"), work: filepath.Join(root, "work")}
	for _, c := range [][]string{{"", "init", "--bare", "-b", "main", r.remote}, {"", "init", "-b", "main", r.work}} {
		if _, err := g.Run(ctx, c[0], c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	r.write(files)
	r.commit("seed", true)
	r.m, err = session.CloneMirror(ctx, g, filepath.Join(root, "mirror.git"), r.remote)
	if err != nil {
		t.Fatal(err)
	}
	r.m.UseClock(clk)
	return r
}

func (r *matrixRig) write(files map[string]string) {
	r.t.Helper()
	for name, content := range files {
		p := filepath.Join(r.work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *matrixRig) commit(msg string, push bool) {
	r.t.Helper()
	cmds := [][]string{{"add", "-A"}, {"commit", "--allow-empty", "-m", msg}}
	if push {
		cmds = append(cmds, []string{"push", r.remote, "HEAD:refs/heads/main"})
	}
	for _, c := range cmds {
		if _, err := r.g.Run(r.ctx, r.work, c...); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *matrixRig) source(name string) ProjectSource {
	return SourceOf(name, r.m, r.m.DefaultHead)
}

func mise(tools string) map[string]string { return map[string]string{"mise.toml": "[tools]\n" + tools} }

// page is what the web page receives: the JSON of GET /v1/tools/versions, served
// by the daemon's own handler over the real views.
func page(t *testing.T, v *Views) server.ToolVersions {
	t.Helper()
	w := httptest.NewRecorder()
	server.Source{ToolVersions: v.Matrix}.Handler().ServeHTTP(w, httptest.NewRequest("GET", server.ToolVersionsPath, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", server.ToolVersionsPath, w.Code, w.Body.String())
	}
	var out server.ToolVersions
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func cell(t *testing.T, tv server.ToolVersions, project, tool string) server.ToolCell {
	t.Helper()
	for _, p := range tv.Projects {
		if p.Project != project {
			continue
		}
		for _, c := range p.Cells {
			if c.Tool == tool {
				return c
			}
		}
	}
	t.Fatalf("no cell %s/%s in %+v", project, tool, tv.Projects)
	return server.ToolCell{}
}

func matrixViews(t *testing.T, clk *clock.Fake, srcs ...ProjectSource) *Views {
	t.Helper()
	store := toolver.NewStore(openStores(t, clk).Global, clk)
	return &Views{Store: store, Clock: clk, Projects: func() []ProjectSource { return srcs }}
}

// test:tool-versions-follow-default-branch (D-560): the cell shows what the
// fetched default branch declares. The same page turns from 一致 to 偏离 when a
// different version lands on the default branch; the owner's checkout (an
// edited file, a local commit not pushed) changes nothing.
func TestToolVersionsFollowDefaultBranch(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	r := newMatrixRig(t, clk, t.TempDir(), mise("go = \"1.27.1\"\nnode = \"22.1.0\"\n"))
	v := matrixViews(t, clk, r.source("demo"))
	if err := v.Store.Set("go", "1.27.1"); err != nil {
		t.Fatal(err)
	}
	if err := v.Store.Set("node", "22.1.0"); err != nil {
		t.Fatal(err)
	}

	tv := page(t, v)
	if c := cell(t, tv, "demo", "go"); c.State != server.CellSame || c.Declared != "1.27.1" {
		t.Fatalf("go = %+v, want same 1.27.1", c)
	}
	if !strings.Contains(tv.Source, "mise.toml") {
		t.Errorf("source = %q, the page must say it reads mise.toml", tv.Source)
	}
	var cols []string
	for _, l := range tv.Tools {
		cols = append(cols, l.Tool)
	}
	if strings.Join(cols, ",") != strings.Join(toolver.Tools(), ",") {
		t.Errorf("columns = %v, want toolver.Tools() %v", cols, toolver.Tools())
	}

	// The owner's checkout: an edited file and a local commit that is not pushed.
	r.write(mise("go = \"1.99.0\"\n"))
	r.commit("local only", false)
	r.write(mise("go = \"1.98.0\"\n"))
	if c := cell(t, page(t, v), "demo", "go"); c.State != server.CellSame {
		t.Fatalf("working checkout leaked into the cell: %+v", c)
	}

	// A different version lands on the default branch and the mirror fetches it.
	r.write(mise("go = \"1.27.2\"\nnode = \"22.1.0\"\n"))
	r.commit("bump go", true)
	if err := r.m.Update(r.ctx); err != nil {
		t.Fatal(err)
	}
	tv = page(t, v)
	if c := cell(t, tv, "demo", "go"); c.State != server.CellDiffers || c.Declared != "1.27.2" {
		t.Fatalf("go after the bump = %+v, want differs 1.27.2", c)
	}
	if c := cell(t, tv, "demo", "node"); c.State != server.CellSame {
		t.Errorf("node = %+v, want same", c)
	}
}

// test:tool-versions-cell-states (D-560): undeclared, a tool the table does not
// lock, partial or non-version declarations (never same), a backend name, and an
// available upgrade record with its first-seen time.
func TestToolVersionsCellStates(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	r := newMatrixRig(t, clk, t.TempDir(), mise("go = \"1.27\"\nnode = \"latest\"\n\"npm:pnpm\" = \"11.2.0\"\nbun = \"1.3.0\"\nuv = {}\n"))
	v := matrixViews(t, clk, r.source("demo"))
	for tool, ver := range map[string]string{"go": "1.27.3", "node": "22.1.0", "pnpm": "11.2.0", "uv": "0.9.0"} {
		if err := v.Store.Set(tool, ver); err != nil {
			t.Fatal(err)
		}
	}
	seen := clk.Now()
	if err := v.Store.NoteAvailable("pnpm", "11.3.0"); err != nil {
		t.Fatal(err)
	}
	tv := page(t, v)
	for _, c := range []struct{ tool, state, declared string }{
		{"go", server.CellDiffers, "1.27"},     // partial: never same as 1.27.3
		{"node", server.CellDiffers, "latest"}, // a word is not a version
		{"pnpm", server.CellSame, "11.2.0"},    // declared as npm:pnpm
		{"bun", server.CellUnlocked, "1.3.0"},  // the table holds no bun
		{"uv", server.CellDiffers, ""},         // declared without a version
		{"python", server.CellUndeclared, ""},  // not in the file
		{"golangci-lint", server.CellUndeclared, ""},
	} {
		got := cell(t, tv, "demo", c.tool)
		if got.State != c.state || got.Declared != c.declared {
			t.Errorf("%s = %+v, want %s %q", c.tool, got, c.state, c.declared)
		}
	}
	if c := cell(t, tv, "demo", "go"); c.Detail == "" {
		t.Error("a partial version carries no note that it is not an exact version")
	}
	for _, l := range tv.Tools {
		switch l.Tool {
		case "pnpm":
			if l.Locked != "11.2.0" || l.Available != "11.3.0" || l.AvailableSince != seen.UTC().Format(time.RFC3339) {
				t.Errorf("pnpm column = %+v", l)
			}
		case "python":
			if l.Locked != "" || l.Available != "" {
				t.Errorf("python column = %+v", l)
			}
		}
	}
}

// test:tool-versions-project-isolation (D-560): a project whose mirror cannot be
// read shows 读不到 with a reason in every cell, never 一致 or 未声明, and the
// healthy project next to it is unaffected. A broken mise.toml is the same.
func TestToolVersionsProjectIsolation(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	root := t.TempDir()
	good := newMatrixRig(t, clk, filepath.Join(root, "good"), mise("go = \"1.27.1\"\n"))
	gone := newMatrixRig(t, clk, filepath.Join(root, "gone"), mise("go = \"1.27.1\"\n"))
	broken := newMatrixRig(t, clk, filepath.Join(root, "broken"), map[string]string{"mise.toml": "[tools\n"})
	bare := newMatrixRig(t, clk, filepath.Join(root, "bare"), map[string]string{"README.md": "x\n"})
	if err := os.RemoveAll(gone.m.Dir); err != nil {
		t.Fatal(err)
	}
	v := matrixViews(t, clk, gone.source("gone"), good.source("good"), broken.source("broken"), bare.source("bare"))
	if err := v.Store.Set("go", "1.27.1"); err != nil {
		t.Fatal(err)
	}
	tv := page(t, v)
	if len(tv.Projects) != 4 || tv.Projects[0].Project != "gone" {
		t.Fatalf("projects = %+v, want the 4 in the order given", tv.Projects)
	}
	if c := cell(t, tv, "good", "go"); c.State != server.CellSame {
		t.Errorf("good/go = %+v, want same", c)
	}
	for _, name := range []string{"gone", "broken"} {
		var row server.ToolProject
		for _, p := range tv.Projects {
			if p.Project == name {
				row = p
			}
		}
		if row.Error == "" {
			t.Errorf("%s: no reason given", name)
		}
		for _, c := range row.Cells {
			if c.State != server.CellUnreadable || c.Detail == "" {
				t.Errorf("%s/%s = %+v, want unreadable with a reason", name, c.Tool, c)
			}
		}
	}
	for _, c := range tv.Projects[3].Cells { // no mise file: really nothing declared
		if c.State != server.CellUndeclared {
			t.Errorf("bare/%s = %+v, want undeclared", c.Tool, c)
		}
	}
}

// test:tool-versions-stale-note (D-560): the row says its data may be old when
// the mirror has not fetched since foremand started, or not within two refresh
// rounds, with the time of the last fetch; a fresh fetch carries no note.
func TestToolVersionsStaleNote(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	r := newMatrixRig(t, clk, t.TempDir(), mise("go = \"1.27.1\"\n"))
	v := matrixViews(t, clk, r.source("demo"))
	row := func() server.ToolProject { return page(t, v).Projects[0] }
	if p := row(); p.StaleNote == "" || p.FetchedAt != "" {
		t.Fatalf("never fetched: %+v, want a note and no time", p)
	}
	if err := r.m.Update(r.ctx); err != nil {
		t.Fatal(err)
	}
	fetched := clk.Now()
	if p := row(); p.StaleNote != "" || p.FetchedAt != fetched.UTC().Format(time.RFC3339) {
		t.Fatalf("fresh: %+v", p)
	}
	clk.Advance(2*session.RefreshEvery + time.Minute)
	p := row()
	if p.StaleNote == "" || !strings.Contains(p.StaleNote, fetched.Format(timeLayout)) {
		t.Fatalf("old fetch: note %q should say it may be old and give %s", p.StaleNote, fetched.Format(timeLayout))
	}
	if c := p.Cells[0]; c.State == server.CellUnreadable {
		t.Errorf("stale data is still shown: %+v", c)
	}
}

// Task 566 (D-560 follow-up, task 566): a tracking-only
// mirror is fetched once an hour, so its fetch is recorded and its note comes
// after two of its own periods; one never fetched, or whose fetches keep
// failing, still shows the note; a normal project keeps its 20 minute limit.
func TestToolVersionsStaleTracked(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	tracked := newMatrixRig(t, clk, t.TempDir(), mise("go = \"1.27.1\"\n"))
	tracked.m.UseClockEvery(clk, time.Hour)
	normal := newMatrixRig(t, clk, t.TempDir(), mise("go = \"1.27.1\"\n"))
	v := matrixViews(t, clk, tracked.source("tracked"), normal.source("normal"))
	note := func(name string) string {
		for _, p := range page(t, v).Projects {
			if p.Project == name {
				return p.StaleNote
			}
		}
		t.Fatalf("no project %s", name)
		return ""
	}
	if note("tracked") == "" {
		t.Fatal("tracked, never fetched: want the note")
	}
	if err := tracked.m.Update(tracked.ctx); err != nil {
		t.Fatal(err)
	}
	if err := normal.m.Update(normal.ctx); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if n := note("tracked"); n != "" {
		t.Errorf("tracked, fetched 1h ago: note %q, want none", n)
	}
	if note("normal") == "" {
		t.Error("normal, fetched 1h ago: want the note")
	}
	if err := os.RemoveAll(tracked.remote); err != nil { // every later fetch fails
		t.Fatal(err)
	}
	if tracked.m.Update(tracked.ctx) == nil {
		t.Fatal("fetch from a removed remote should fail")
	}
	clk.Advance(time.Hour + time.Minute)
	if note("tracked") == "" {
		t.Error("tracked, fetches failing for over 2h: want the note")
	}
}

// test:tool-versions-panic-isolated (D-560): a panic while reading one project
// is logged and shows that project as unreadable; the other projects and the
// process are unaffected.
func TestToolVersionsPanicIsolated(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	good := newMatrixRig(t, clk, t.TempDir(), mise("go = \"1.27.1\"\n"))
	boom := good.source("boom")
	boom.TreeFiles = func(context.Context, string) ([]string, error) { panic("tree exploded") }
	v := matrixViews(t, clk, boom, good.source("good"))
	var logged []string
	var mu sync.Mutex
	v.Logf = func(f string, a ...any) { mu.Lock(); logged = append(logged, fmt.Sprintf(f, a...)); mu.Unlock() }
	if err := v.Store.Set("go", "1.27.1"); err != nil {
		t.Fatal(err)
	}
	tv := page(t, v)
	if c := cell(t, tv, "good", "go"); c.State != server.CellSame {
		t.Errorf("good/go = %+v, want same", c)
	}
	row := tv.Projects[0]
	if row.Project != "boom" || row.Error == "" || len(row.Cells) == 0 {
		t.Fatalf("boom row = %+v, want an error and a cell per tool", row)
	}
	for _, c := range row.Cells {
		if c.State != server.CellUnreadable || c.Detail == "" {
			t.Errorf("boom/%s = %+v, want unreadable with a reason", c.Tool, c)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logged) != 1 || !strings.Contains(logged[0], "boom") || !strings.Contains(logged[0], "tree exploded") {
		t.Errorf("log = %q, want one line naming the project and the panic", logged)
	}
}

// test:tool-versions-shows-checked-at (D-572): the page data carries the time of
// the last complete version check next to each tool's locked version and its
// recorded time, so /tools can show "版本 + 上次检测". Before the first check it
// is empty (shown as 从未), never a made-up time.
func TestToolVersionsShowsCheckedAt(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	v := matrixViews(t, clk)
	if err := v.Store.Set("go", "1.27.1"); err != nil {
		t.Fatal(err)
	}
	if tv := page(t, v); tv.CheckedAt != "" {
		t.Fatalf("checked_at = %q before any check, want empty", tv.CheckedAt)
	}
	v.Watch = fakeWatch{toolmise.Status{CheckedAt: time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)}}
	tv := page(t, v)
	if tv.CheckedAt != "2026-12-21T09:30:00Z" {
		t.Errorf("checked_at = %q, want 2026-12-21T09:30:00Z", tv.CheckedAt)
	}
	if tv.Tools[0].Tool != "go" || tv.Tools[0].Locked != "1.27.1" || tv.Tools[0].LockedAt != "2026-12-20T08:00:00Z" {
		t.Errorf("go column = %+v, want locked 1.27.1 recorded 2026-12-20T08:00:00Z", tv.Tools[0])
	}
}
