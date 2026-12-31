package shipcmd_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/cli/shipcmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops/ship"
	"github.com/andrewrong/foreman/internal/ops/ship/gate"
	"github.com/andrewrong/foreman/internal/testkit"
)

// Made-up values, assembled here so that no scanner reads them in this file.
func fakeToken() string { return "ghp_" + "r7Kq2mXv9TzB4nLc8WjD1sFh6PgY3aUe5Ro0" }
func fakeKey() string   { return "Zq8vR2mK7pXw4nTb9cLd" + "3sHf6jYg1aUe5oQi" }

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

func (e *shipEnv) shipStub(g *privacyGates, args ...string) (int, string) {
	var o bytes.Buffer
	g.e, g.calls = e, nil
	code := shipcmd.RunGates(clock.Real(), func(gate.Config) ship.Gates { return g },
		append([]string{"--dir", e.repo, "--no-deploy"}, args...), &o, &o)
	return code, o.String()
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
// nothing, the report has every want and none of the values.
func (e *shipEnv) held(before string, code int, out string, want ...string) {
	e.t.Helper()
	if after := e.git(e.remote, "for-each-ref"); after != before {
		e.t.Errorf("the remote changed:\n%s\n->\n%s\n%s", before, after, out)
	}
	if code == ship.ExitOK {
		e.t.Errorf("exit 0:\n%s", out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			e.t.Errorf("missing %q in:\n%s", w, out)
		}
	}
	for _, v := range []string{fakeToken(), fakeKey(), globalWord, projectWord} {
		if strings.Contains(out, v) {
			e.t.Errorf("the report holds a value:\n%s", out)
		}
	}
}

// findings ships one branch per kind of thing the gate refuses.
func (e *shipEnv) findings(t *testing.T, before string) {
	short := func(ref string) string { return e.git(e.repo, "rev-parse", ref)[:8] }
	e.t = t
	cases := []struct {
		name string
		fill func()
		want []string // {tip} is the branch's commit
	}{
		{"token", func() { e.commit("a/t.go", "package a\n\nconst T = \""+fakeToken()+"\"\n", "add") },
			[]string{"a/t.go@{tip}:3", "github-pat"}},
		{"generic-key", func() { e.commit("conf.txt", "api_key = \""+fakeKey()+"\"\n", "add") },
			[]string{"conf.txt@{tip}:1", "generic-api-key"}},
		{"global-word", func() { e.commit("notes.txt", "about "+globalWord+"\n", "add") },
			[]string{"notes.txt@{tip}:1", "owner-literal"}},
		{"project-word", func() { e.commit("notes.txt", "about "+projectWord+"\n", "add") },
			[]string{"notes.txt@{tip}:1", "owner-literal"}},
		{"message", func() { e.commit("m.txt", "clean\n", "use "+fakeToken()) },
			[]string{"{tip}", "github-pat"}},
		{"asset", func() { e.commit("logo.png", "\x89PNG\x00\x00"+fakeToken()+"\x00", "add") },
			[]string{"logo.png@{tip}", "github"}},
		{"control-char", func() { e.commit("c.txt", "clean\n", "a\x1bmessage") },
			[]string{"commit:{tip}", "control-character"}},
		{"identity", func() {
			e.write(e.repo, "i.txt", "clean\n")
			e.git(e.repo, "add", "-A")
			e.git(e.repo, "-c", "user.name=someone", "commit", "-q", "-m", "add")
		}, []string{"commit:{tip}", "commit-identity"}},
		// A newly added allow mark hides nothing: nobody is asked in a ship.
		{"marked-token", func() { e.commit("m.go", "package a\n\nconst T = \""+fakeToken()+"\" // gitleaks:allow\n", "add") },
			[]string{"m.go@{tip}:3", "github", runTime}},
		{"marked-key", func() { e.commit("conf.txt", "api_key = \""+fakeKey()+"\" # gitleaks:allow\n", "add") },
			[]string{"conf.txt@{tip}:1", "generic-api-key", runTime}},
		{"marked-privguard", func() { e.commit("notes.txt", globalWord+" privguard:allow why\n", "add") },
			[]string{"notes.txt@{tip}:1", "owner-literal", runTime}},
		{"marked-message", func() { e.commit("m.txt", "clean\n", "api_key = \""+fakeKey()+"\" gitleaks:allow") },
			[]string{"{tip}", "generic-api-key", runTime}},
		{"marked-merge-message", func() {
			e.side("marked-merge-message")
			e.git(e.repo, "merge", "-q", "--no-ff", "-m", "use "+fakeToken()+" privguard:allow why", "side")
			e.git(e.repo, "branch", "-q", "-D", "side")
		}, []string{"{tip}", "github", runTime}},
		{"merge-only", func() {
			e.side("merge-only")
			e.git(e.repo, "merge", "-q", "--no-ff", "--no-commit", "side")
			e.commit("evil.txt", fakeToken()+"\n", "merge side")
			e.git(e.repo, "branch", "-q", "-D", "side")
		}, []string{"evil.txt@{tip}", "github"}},
	}
	for _, c := range cases {
		e.t = t
		b := e.branch(c.name, c.fill)
		tip := short(b)
		code, out := e.shipStub(&privacyGates{}, "--skip", "deadcode", "--skip", "advisor", "--skip", "size", "--no-red-check", b, b)
		var want []string
		for _, w := range c.want {
			want = append(want, strings.ReplaceAll(w, "{tip}", tip))
		}
		e.held(before, code, out, want...)
		if code != ship.ExitGate {
			t.Errorf("%s: exit %d", c.name, code)
		}
	}
}

// test:ship-own-gate (D-715): what ship would push passes foreman's own privacy
// gate first; whatever it refuses never reaches the remote.
func TestShipOwnGate(t *testing.T) {
	e := newShipEnv(t)
	before := e.git(e.remote, "for-each-ref")

	t.Run("findings", func(t *testing.T) { e.findings(t, before) })

	clean := e.branch("clean", func() { e.commit("ok.txt", "clean\n", "ok") })
	e.t = t

	t.Run("early", func(t *testing.T) {
		e.t = t
		g := &privacyGates{}
		code, out := e.shipStub(g, "task/token")
		e.held(before, code, out, "github-pat")
		if got := strings.Join(g.calls, "|"); strings.Contains(got, "fast") || strings.Contains(got, "slow") {
			t.Errorf("gates ran before the finding was reported: %q", got)
		}
	})

	t.Run("commit ship creates", func(t *testing.T) {
		e.t = t
		b := e.branch("regen", func() {
			e.commit("tools/testtrace.rb", "File.write('spec/tests.yaml', '"+fakeToken()+"')\nputs 'specs=0 uncovered=0'\n", "tool")
		})
		e.write(e.repo, "spec/tests.yaml", "tests: []\n")
		e.git(e.repo, "add", "-A")
		e.git(e.repo, "commit", "-q", "-m", "index")
		e.git(e.repo, "push", "-q", "origin", "dev/v1")
		base := e.git(e.remote, "for-each-ref")
		code, out := e.shipStub(&privacyGates{}, b)
		e.held(base, code, out, "spec/tests.yaml@", "github")
		e.git(e.repo, "reset", "-q", "--hard", "HEAD^")
		e.git(e.repo, "push", "-q", "-f", "origin", "dev/v1")
	})

	t.Run("commit added after the gate", func(t *testing.T) {
		e.t = t
		code, out := e.shipStub(&privacyGates{fastWrites: map[string]string{"late.txt": fakeToken() + "\n"}}, clean)
		e.held(before, code, out, "late.txt@", "github")
	})

	t.Run("check reports it", func(t *testing.T) {
		e.t = t
		g := &privacyGates{}
		code, out := e.shipStub(g, "--check", "task/token")
		e.held(before, code, out, "gate privacy: FAIL", "a/t.go@", "gate fast: PASS")
	})

	terms := filepath.Join(e.home, "config", "sensitive-terms.txt")
	project := filepath.Join(e.home, "config", "projects", "foreman.terms.txt")
	t.Run("lists", func(t *testing.T) {
		for name, c := range map[string]struct{ path, body, want string }{
			"missing global":   {terms, "", "config/sensitive-terms.txt"},
			"empty global":     {terms, "# nothing\n", "config/sensitive-terms.txt"},
			"unusable global":  {terms, globalWord + " # why\n", "config/sensitive-terms.txt"},
			"unusable project": {project, "\xff\xfe" + projectWord, "config/projects/foreman.terms.txt"},
		} {
			t.Run(name, func(t *testing.T) {
				e.t = t
				swap(t, c.path, c.body)
				code, out := e.shipStub(&privacyGates{}, clean)
				e.held(before, code, out, c.want)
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
		code, out := e.shipStub(&privacyGates{}, clean)
		e.held(before, code, out, "gate could not run")
	})

	t.Run("clean", func(t *testing.T) {
		e.t = t
		// The identity is the operator's, set outside the repository (D-466).
		global := filepath.Join(t.TempDir(), "gitconfig")
		testkit.WriteFile(t, global, "[user]\n\tname = t\n\temail = t@users.noreply.example\n")
		t.Setenv("GIT_CONFIG_GLOBAL", global)
		e.git(e.repo, "config", "--unset", "user.name")
		e.git(e.repo, "config", "--unset", "user.email")
		code, out := e.shipStub(&privacyGates{}, clean)
		if code != ship.ExitOK {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if dev, ci := e.git(e.remote, "rev-parse", "dev/v1"), e.git(e.remote, "rev-parse", "ci/dev"); dev != ci ||
			e.git(e.remote, "show", "dev/v1:ok.txt") != "clean" {
			t.Errorf("remote dev %s ci %s:\n%s", dev, ci, out)
		}
	})
}
