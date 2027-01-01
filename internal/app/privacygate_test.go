package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

type reportsClean struct{}

func (reportsClean) Scan(context.Context, string, string, string, string) ([]privguard.Finding, error) {
	return nil, nil
}

// test:gate-proof-uses-pinned-scanner (D-704): a configuration that names no
// scanner, which is every one a daemon loads, gates with the pinned gitleaks;
// only test code puts another one in.
func TestGateProofUsesPinnedScanner(t *testing.T) {
	t.Parallel()
	dir := testkit.ShortDir(t, "gp")
	testkit.Git(t, dir, "init", "-q", "-b", "main")
	testkit.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "seed")
	_, secret := testkit.FakeSecret()
	testkit.WriteFiles(t, dir, map[string]string{"cfg.txt": secret})
	testkit.Git(t, dir, "add", "-A")
	testkit.Git(t, dir, "commit", "-q", "-m", "add config")

	pinned, ok := (&App{}).gateProof(Config{}).Leaks.(leaks.Scanner)
	if !ok || len(pinned.Argv) != 0 {
		t.Fatalf("default scanner %#v, want the pinned gitleaks", (&App{}).gateProof(Config{}).Leaks)
	}
	found, err := pinned.Scan(context.Background(), dir, "HEAD~1", "HEAD", "")
	if err != nil || len(found) != 1 {
		t.Errorf("the default scanner found %v, err %v, want the one credential", found, err)
	}
	if got := (&App{}).gateProof(Config{Leaks: reportsClean{}}).Leaks; got != (reportsClean{}) {
		t.Errorf("an injected scanner is not used: %#v", got)
	}
}

// test:gate-pr-text-is-scanned (D-708): what the daemon sends to GitHub as pull
// request or merge text passes gitleaks too, unless the project waives it.
func TestGatePrTextIsScanned(t *testing.T) {
	t.Parallel()
	cfg := Config{Home: testkit.ShortDir(t, "pt"), Project: "p"}
	_, secret := testkit.FakeSecret()
	// Without a usable global list nothing is sent, waived or not, and it is no
	// finding: nobody is asked to change the text.
	for _, waive := range []string{"", "scanned elsewhere"} {
		cfg.SecretScanWaive = waive
		got, _, err := (&App{}).textChecker(cfg).Check("a plain body")
		var refused *privguard.Refusal
		if err == nil || errors.As(err, &refused) || got.String() != "" {
			t.Errorf("no list, waive %q: sent %q, err %v", waive, got.String(), err)
		}
	}
	testkit.WriteFile(t, TermsPath(cfg.Home), "fixtureownerword\n")
	for _, c := range []struct {
		name, waive, text string
		sent              bool
	}{{"clean", "", "a plain body", true}, {"secret", "", secret, false}, {"waived", "scanned elsewhere", secret, true}} {
		cfg.SecretScanWaive = c.waive
		got, _, err := (&App{}).textChecker(cfg).Check(c.text)
		if (err == nil) != c.sent || (got.String() != "") != c.sent {
			t.Errorf("%s: sent %q, err %v", c.name, got.String(), err)
		}
	}
}

// test:gate-pr-text-needs-required-terms (D-718): a project that declares its
// own word list sends no pull request or merge text while the list has no word.
func TestGatePrTextNeedsRequiredTerms(t *testing.T) {
	t.Parallel()
	cfg := Config{Home: testkit.ShortDir(t, "rt"), Project: "p", RequireTerms: true, SecretScanWaive: "not under test"}
	testkit.WriteFile(t, TermsPath(cfg.Home), "fixtureownerword\n")
	own := ProjectTermsPath(cfg.Home, "p")
	for _, list := range []string{"missing", "", "# only a comment\n"} {
		if list != "missing" {
			testkit.WriteFile(t, own, list)
		}
		got, _, err := (&App{}).textChecker(cfg).Check("a plain body")
		var refused *privguard.Refusal
		if err == nil || errors.As(err, &refused) || got.String() != "" || !strings.Contains(err.Error(), "require_terms") {
			t.Errorf("list %q: sent %q, err %v", list, got.String(), err)
		}
	}
	testkit.WriteFile(t, own, "fixtureprojectword\n")
	if got, _, err := (&App{}).textChecker(cfg).Check("a plain body"); err != nil || got.String() != "a plain body" {
		t.Errorf("with the list: sent %q, err %v", got.String(), err)
	}
}

// test:gate-status-names-suspicious-lines (D-718): a gate run with a word line
// that probably matches nothing passes, and `foreman status` says so.
func TestGateStatusNamesSuspiciousLines(t *testing.T) {
	t.Parallel()
	cfg := scriptedConfig(shortHome(t), seedRemote(t, shortHome(t)), newWorkflowHub(t).srv.URL)
	a := composeApp(t, cfg)
	project := a.Projects[0].ProjectID
	cfg.Project, cfg.Leaks = project, reportsClean{}
	dir := testkit.NewRepo(t, map[string]string{"a.txt": "a\n"})
	status := func(list string) string {
		testkit.WriteFile(t, TermsPath(cfg.Home), list)
		gate := privguard.PushGate{TermsPath: TermsPath(cfg.Home), ProjectTermsPath: ProjectTermsPath(cfg.Home, project)}
		if err := a.gateProof(cfg).Scan(context.Background(), gate, "r1", "", dir, "HEAD", "HEAD"); err != nil {
			t.Fatal(err)
		}
		return strings.Join(a.GateLines(), "\n")
	}
	const says = "敏感词表有 1 行可能匹配不到"
	if got := status("other\nfixtureword#note\n"); !strings.Contains(got, says) || strings.Contains(got, "fixtureword") {
		t.Errorf("status %q", got)
	}
	if got := status("other\n"); !strings.Contains(got, "结果通过") || strings.Contains(got, says) {
		t.Errorf("status with a good list %q", got)
	}
}

// A project whose gitleaks is waived says so in `foreman status` (D-708).
func TestGateWaiverShowsInStatus(t *testing.T) {
	t.Parallel()
	cfg := scriptedConfig(shortHome(t), seedRemote(t, shortHome(t)), newWorkflowHub(t).srv.URL)
	cfg.SecretScanWaive = "scanned elsewhere"
	got := strings.Join(composeApp(t, cfg).GateLines(), "\n")
	if !strings.Contains(got, "gitleaks 已豁免") || !strings.Contains(got, "scanned elsewhere") {
		t.Errorf("status line %q", got)
	}
}

// test:gate-accepts-only-own-commits (D-708): through the daemon's proof, a
// commit of another identity or with a control character is a refusal the coder
// gets back, and a commit GitHub already has is not judged again.
func TestGateAcceptsOnlyOwnCommits(t *testing.T) {
	t.Parallel()
	dir := testkit.ShortDir(t, "oc")
	testkit.Git(t, dir, "init", "-q", "-b", "main")
	testkit.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "seed")
	home := testkit.ShortDir(t, "oh")
	testkit.WriteFile(t, TermsPath(home), "fixtureownerword\n")
	cfg := Config{Home: home, Project: "p", SessionGit: wsgit.Identity{Name: "coder", Email: "coder@users.noreply.example"}}
	proof := (&App{}).gateProof(cfg)
	proof.Record = nil
	scan := func() error {
		return proof.Scan(context.Background(), privguard.PushGate{TermsPath: TermsPath(home)}, "r1", "", dir, "HEAD~1", "HEAD")
	}
	commit := func(name, message string) {
		testkit.Git(t, dir, "-c", "user.name="+name, "-c", "user.email="+name+"@users.noreply.example", "commit", "-q", "--allow-empty", "-m", message)
	}
	for _, c := range []struct {
		name, message string
		ok            bool
	}{{"coder", "s", true}, {"foreman", "s", true}, {"someone", "s", false}, {"coder", "s\x1ehidden", false}} {
		commit(c.name, c.message)
		var refused *privguard.Refusal
		if err := scan(); (err == nil) != c.ok || (!c.ok && !errors.As(err, &refused)) {
			t.Errorf("%s %q: %v", c.name, c.message, err)
		}
	}
	commit("someone", "made on GitHub")
	testkit.Git(t, dir, "update-ref", "refs/foreman/remote/foreman/r1", "HEAD")
	if err := scan(); err != nil {
		t.Errorf("a published commit: %v", err)
	}
}

// test:gate-unusable-list-never-crashes (D-714): a list privguard would panic on
// stops the pull request text with an error that quotes nothing of it, and the
// line redactor the same way.
func TestGateUnusableListNeverCrashes(t *testing.T) {
	t.Parallel()
	const word = "fixtureownerword"
	for name, list := range map[string][2]string{
		"global utf16":   {"\xff\xfef\x00i\x00x\x00\n\x00", ""},
		"global byte":    {word + "\xff\n", ""},
		"project byte":   {"other\n", word + "\xff\n"},
		"comment behind": {word + " // mine\n", ""},
	} {
		cfg := Config{Home: shortHome(t), Project: "p", SecretScanWaive: "not under test"}
		testkit.WriteFile(t, TermsPath(cfg.Home), list[0])
		if list[1] != "" {
			testkit.WriteFile(t, ProjectTermsPath(cfg.Home, "p"), list[1])
		}
		got, _, err := (&App{}).textChecker(cfg).Check("a body with " + word)
		if err == nil || got.String() != "" || strings.Contains(err.Error(), word) || !strings.Contains(err.Error(), "cannot be used") {
			t.Errorf("%s: sent %q, err %v", name, got.String(), err)
		}
		if list[1] != "" {
			continue // the redactor reads the global list only
		}
		if out, _, err := RedactText(cfg.Home, "a line with "+word); err == nil || out != "" || strings.Contains(err.Error(), word) {
			t.Errorf("%s: redacted %q, err %v", name, out, err)
		}
	}
}
