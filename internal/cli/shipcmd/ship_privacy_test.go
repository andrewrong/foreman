package shipcmd_test

import (
	"bytes"
	"context"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/cli/shipcmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops/ship"
	"github.com/andrewrong/foreman/internal/ops/ship/gate"
	"github.com/andrewrong/foreman/internal/testkit"
)

// Made-up values, assembled here so that no scanner reads them in this file.
func fakeKey() string { return "Zq8vR2mK7pXw4nTb9cLd" + "3sHf6jYg1aUe5oQi" }

const (
	globalWord  = "zebrafish-codename"
	projectWord = "quokka-codename"
	// What the report tells an author whose allow mark did not count.
	runTime = "build the fake value at run time"
)

// privacyGates are the gates of a run under test: they count their calls, and
// fast may add a commit to the merged tree.
type privacyGates struct {
	stubGates
	fastWrites map[string]string
	e          *shipEnv
}

func (g *privacyGates) Fast(ctx context.Context, in ship.GateInput) error {
	for rel, body := range g.fastWrites {
		g.e.write(g.dir, rel, body)
		g.e.git(g.dir, "add", "-A")
		g.e.git(g.dir, "commit", "-q", "-m", "late")
	}
	return g.stubGates.Fast(ctx, in)
}

// branch makes task/<name> off dev/v1 with what fill commits.
func (e *shipEnv) branch(name string, fill func()) string {
	e.t.Helper()
	e.git(e.repo, "checkout", "-q", "-b", "task/"+name, "dev/v1")
	fill()
	e.git(e.repo, "checkout", "-q", "dev/v1")
	return "task/" + name
}

func (e *shipEnv) commit(rel, body, msg string) {
	e.t.Helper()
	e.write(e.repo, rel, body)
	e.git(e.repo, "add", "-A")
	e.git(e.repo, "commit", "-q", "-m", msg)
}

// expired is a clock whose privacy gate time limit has already passed.
type expired struct{ clock.Clock }

func (c expired) NewTimer(d time.Duration) clock.Timer {
	if d == stagecheck.GateTimeLimit {
		fake := clock.NewFake(c.Now())
		t := fake.NewTimer(0)
		fake.Advance(time.Nanosecond)
		return t
	}
	return c.Clock.NewTimer(d)
}

// wired is the run the command builds from this home and repository, on a fake
// clock and without the machine-load wait.
func (e *shipEnv) wired(g ship.Gates, out *bytes.Buffer) *ship.Ship {
	e.t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	e.now = clk.Now
	s, err := shipcmd.BuildShip(clk, func(gate.Config) ship.Gates { return g }, e.home, e.repo, out)
	if err != nil {
		e.t.Fatal(err)
	}
	s.Pressure = nil
	return s
}

// shipStub ships branch with g as the other gates.
func (e *shipEnv) shipStub(g *privacyGates, branch string, check bool) (int, string) {
	e.t.Helper()
	var o bytes.Buffer
	g.e = e
	s := e.wired(g, &o)
	s.Branches, s.NoDeploy, s.Check = []string{branch}, true, check
	return s.Run(context.Background()), o.String()
}

// scan asks the gate itself, without a ship, about what branch adds to dev/v1.
func (e *shipEnv) scan(branch string) error {
	e.t.Helper()
	var o bytes.Buffer
	return e.wired(&stubGates{}, &o).Privacy(context.Background(), e.repo, e.git(e.repo, "rev-parse", "dev/v1"), e.git(e.repo, "rev-parse", branch))
}

// reports asserts that the report has every want and none of the values.
func (e *shipEnv) reports(out string, want ...string) {
	e.t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			e.t.Errorf("missing %q in:\n%s", w, out)
		}
	}
	for _, v := range []string{testkit.FakeToken(), fakeKey(), globalWord, projectWord, "reason-id", "marker"} {
		if strings.Contains(out, v) {
			e.t.Errorf("the report holds a value, or teaches a mark:\n%s", out)
		}
	}
}

// refuses asserts that the gate turns branch down with a report holding want.
func (e *shipEnv) refuses(branch string, want ...string) {
	e.t.Helper()
	err := e.scan(branch)
	if err == nil {
		e.t.Errorf("%s passed the gate", branch)
		return
	}
	e.reports(err.Error(), want...)
}

// side commits on task/<name> and on a new branch "side" off dev/v1, leaving
// task/<name> checked out for the merge.
func (e *shipEnv) side(name string) {
	e.commit("x.txt", "clean\n", "x")
	e.git(e.repo, "checkout", "-q", "-b", "side", "dev/v1")
	e.commit("y.txt", "clean\n", "y")
	e.git(e.repo, "checkout", "-q", "task/"+name)
}

// swap gives path the body ("": removes it) until the test ends.
func swap(t *testing.T, path, body string) {
	t.Helper()
	keep, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testkit.WriteFile(t, path, string(keep)) })
	if body != "" {
		testkit.WriteFile(t, path, body)
	} else if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// held asserts that the ship stopped at the gate: the bare remote received
// nothing and the report is as reports wants it.
func (e *shipEnv) held(before string, code int, out string, want ...string) {
	e.t.Helper()
	if after := e.git(e.remote, "for-each-ref"); after != before {
		e.t.Errorf("the remote changed:\n%s\n->\n%s\n%s", before, after, out)
	}
	if code != ship.ExitGate {
		e.t.Errorf("exit %d:\n%s", code, out)
	}
	e.reports(out, want...)
}

// findings asks the gate about one branch per kind of thing it refuses.
func (e *shipEnv) findings(t *testing.T) {
	cases := []struct {
		name string
		fill func()
		want []string // {tip} is the branch's commit
	}{
		{"token", func() { e.commit("a/t.go", "package a\n\nconst T = \""+testkit.FakeToken()+"\"\n", "add") },
			[]string{"a/t.go@{tip}:3", "github-pat"}},
		{"generic-key", func() { e.commit("conf.txt", "api_key = \""+fakeKey()+"\"\n", "add") },
			[]string{"conf.txt@{tip}:1", "generic-api-key"}},
		{"global-word", func() { e.commit("notes.txt", "about "+globalWord+"\n", "add") },
			[]string{"notes.txt@{tip}:1", "owner-literal"}},
		{"project-word", func() { e.commit("notes.txt", "about "+projectWord+"\n", "add") },
			[]string{"notes.txt@{tip}:1", "owner-literal"}},
		{"message", func() { e.commit("m.txt", "clean\n", "use "+testkit.FakeToken()) },
			[]string{"{tip}", "github-pat"}},
		{"asset", func() { e.commit("logo.png", "\x89PNG\x00\x00"+testkit.FakeToken()+"\x00", "add") },
			[]string{"logo.png@{tip}", "github"}},
		{"control-char", func() { e.commit("c.txt", "clean\n", "a\x1bmessage") },
			[]string{"commit:{tip}", "control-character"}},
		{"identity", func() {
			e.write(e.repo, "i.txt", "clean\n")
			e.git(e.repo, "add", "-A")
			e.git(e.repo, "-c", "user.name=someone", "commit", "-q", "-m", "add")
		}, []string{"commit:{tip}", "commit-identity"}},
		// A newly added allow mark hides nothing: nobody is asked in a ship.
		{"marked-token", func() {
			e.commit("m.go", "package a\n\nconst T = \""+testkit.FakeToken()+"\" // gitleaks:allow\n", "add")
		},
			[]string{"m.go@{tip}:3", "github", runTime}},
		{"marked-key", func() { e.commit("conf.txt", "api_key = \""+fakeKey()+"\" # gitleaks:allow\n", "add") },
			[]string{"conf.txt@{tip}:1", "generic-api-key", runTime}},
		{"marked-privguard", func() { e.commit("notes.txt", globalWord+" privguard:allow why\n", "add") },
			[]string{"notes.txt@{tip}:1", "owner-literal", runTime}},
		// A new reason would let marks count later (D-723).
		{"new-reason", func() {
			e.commit(".privguard/allow.yaml", "reasons:\n  - id: mine\n    why: trust me\n", "add")
		}, []string{".privguard/allow.yaml@{tip}:2", "allow-reason", "counts only after the owner has approved it"}},
		{"marked-message", func() { e.commit("m.txt", "clean\n", "api_key = \""+fakeKey()+"\" gitleaks:allow") },
			[]string{"{tip}", "generic-api-key", runTime}},
		{"marked-merge-message", func() {
			e.side("marked-merge-message")
			e.git(e.repo, "merge", "-q", "--no-ff", "-m", "use "+testkit.FakeToken()+" privguard:allow why", "side")
			e.git(e.repo, "branch", "-q", "-D", "side")
		}, []string{"{tip}", "github", runTime}},
		{"merge-only", func() {
			e.side("merge-only")
			e.git(e.repo, "merge", "-q", "--no-ff", "--no-commit", "side")
			e.commit("evil.txt", testkit.FakeToken()+"\n", "merge side")
			e.git(e.repo, "branch", "-q", "-D", "side")
		}, []string{"evil.txt@{tip}", "github"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			b := e.branch(c.name, c.fill)
			tip := e.git(e.repo, "rev-parse", b)[:8]
			var want []string
			for _, w := range c.want {
				want = append(want, strings.ReplaceAll(w, "{tip}", tip))
			}
			e.refuses(b, want...)
		})
	}
}

// test:ship-own-gate (D-715): what ship would push passes foreman's own privacy
// gate first; whatever it refuses never reaches the remote.
func TestShipOwnGate(t *testing.T) {
	e := newShipEnv(t)
	before := e.git(e.remote, "for-each-ref")

	t.Run("findings", e.findings)

	t.Run("local attributes", func(t *testing.T) {
		e.t = t
		e.write(e.repo, ".git/info/attributes", "* -diff\n")
		defer e.write(e.repo, ".git/info/attributes", "")
		e.refuses("task/generic-key", "conf.txt@", "generic-api-key")
	})

	e.t = t
	clean := e.branch("clean", func() { e.commit("ok.txt", "clean\n", "ok") })

	// A few whole ships show the wiring: what a bare remote receives.
	t.Run("early", func(t *testing.T) {
		e.t = t
		g := &privacyGates{}
		code, out := e.shipStub(g, "task/token", false)
		e.held(before, code, out, "github-pat")
		if got := strings.Join(g.calls, "|"); strings.Contains(got, "fast") || strings.Contains(got, "slow") {
			t.Errorf("gates ran before the finding was reported: %q", got)
		}
	})

	t.Run("commit ship creates", func(t *testing.T) {
		e.t = t
		b := e.branch("regen", func() {
			e.commit("tools/testtrace.rb", "File.write('spec/tests.yaml', '"+testkit.FakeToken()+"')\nputs 'specs=0 uncovered=0'\n", "tool")
		})
		e.write(e.repo, "spec/tests.yaml", "tests: []\n")
		e.git(e.repo, "add", "-A")
		e.git(e.repo, "commit", "-q", "-m", "index")
		e.git(e.repo, "push", "-q", "origin", "dev/v1")
		base := e.git(e.remote, "for-each-ref")
		code, out := e.shipStub(&privacyGates{}, b, false)
		e.held(base, code, out, "spec/tests.yaml@", "github")
		e.git(e.repo, "reset", "-q", "--hard", "HEAD^")
		e.git(e.repo, "push", "-q", "-f", "origin", "dev/v1")
	})

	t.Run("commit added after the gate", func(t *testing.T) {
		e.t = t
		code, out := e.shipStub(&privacyGates{fastWrites: map[string]string{"late.txt": testkit.FakeToken() + "\n"}}, clean, false)
		e.held(before, code, out, "late.txt@", "github")
	})

	t.Run("check reports it", func(t *testing.T) {
		e.t = t
		g := &privacyGates{}
		code, out := e.shipStub(g, "task/token", true)
		e.held(before, code, out, "gate privacy: FAIL", "a/t.go@", "gate fast: PASS")
	})

	terms := filepath.Join(e.home, "config", "sensitive-terms.txt")
	project := filepath.Join(e.home, "config", "projects", "foreman.terms.txt")
	t.Run("lists", func(t *testing.T) {
		for name, c := range map[string]struct{ path, body, want string }{
			"missing global":   {terms, "", "config/sensitive-terms.txt"},
			"empty global":     {terms, "# nothing\n", "config/sensitive-terms.txt"},
			"unusable global":  {terms, globalWord + " // why\n", "config/sensitive-terms.txt"},
			"unusable project": {project, "\xff\xfe" + projectWord, "config/projects/foreman.terms.txt"},
		} {
			t.Run(name, func(t *testing.T) {
				e.t = t
				swap(t, c.path, c.body)
				e.refuses(clean, c.want)
			})
		}
	})

	t.Run("scanner", func(t *testing.T) {
		e.t = t
		bin := t.TempDir()
		for name, script := range map[string]string{"gitleaks": "#!/bin/sh\necho 0.0.0\nexit 1\n", "mise": "#!/bin/sh\nexit 1\n"} {
			testkit.WriteFileMode(t, filepath.Join(bin, name), script, 0o755)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		// A waiver in the project file is not read for foreman's own repository.
		pf := filepath.Join(e.home, "config", "projects", "foreman.toml")
		keep, err := os.ReadFile(pf)
		if err != nil {
			t.Fatal(err)
		}
		swap(t, pf, string(keep)+"secret_scan_waive = \"off\"\n")
		e.refuses(clean, "gate could not run")
	})

	// D-740: neither a scan over its limit nor a report nobody can read passes.
	t.Run("scanner report and limit", func(t *testing.T) {
		e.t = t
		bin := t.TempDir()
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		fake := func(scan string) {
			testkit.WriteFileMode(t, filepath.Join(bin, "gitleaks"), "#!/bin/sh\n[ \"$1\" = version ] && { echo "+leaks.Version+"; exit 0; }\n"+scan+"\n", 0o755)
		}
		fake(`while [ $# -gt 0 ]; do [ "$1" = --report-path ] && echo nonsense > "$2"; shift; done`)
		e.refuses(clean, "gate could not run", "no usable report")
		fake("exec sleep 60") // killed when the gate gives up
		var o bytes.Buffer
		s, err := shipcmd.BuildShip(expired{clock.NewFake(time.Unix(1_800_000_000, 0))}, func(gate.Config) ship.Gates { return &stubGates{} }, e.home, e.repo, &o)
		if err != nil {
			t.Fatal(err)
		}
		err = s.Privacy(context.Background(), e.repo, e.git(e.repo, "rev-parse", "dev/v1"), e.git(e.repo, "rev-parse", clean))
		if err == nil || !strings.Contains(err.Error(), "time limit") {
			t.Errorf("a scan over its limit: %v", err)
		}
	})

	t.Run("clean", func(t *testing.T) {
		e.t = t
		// The identity is the operator's, set outside the repository (D-466).
		global := filepath.Join(t.TempDir(), "gitconfig")
		testkit.WriteFile(t, global, "[user]\n\tname = t\n\temail = t@users.noreply.example\n")
		t.Setenv("GIT_CONFIG_GLOBAL", global)
		e.git(e.repo, "config", "--unset", "user.name")
		e.git(e.repo, "config", "--unset", "user.email")
		code, out := e.shipStub(&privacyGates{}, clean, false)
		if code != ship.ExitOK {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if dev, ci := e.git(e.remote, "rev-parse", "dev/v1"), e.git(e.remote, "rev-parse", "ci/dev"); dev != ci ||
			e.git(e.remote, "show", "dev/v1:ok.txt") != "clean" {
			t.Errorf("remote dev %s ci %s:\n%s", dev, ci, out)
		}
	})
}
