package notice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/testkit"
)

type gateLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *gateLog) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := fmt.Sprintf(format, args...); strings.HasPrefix(s, "privacy gate: ") {
		l.lines = append(l.lines, s)
	}
}

func (l *gateLog) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) == 0 {
		return ""
	}
	return l.lines[len(l.lines)-1]
}

func composeGated(t *testing.T, tune func(*app.Config)) (*app.App, app.Config, *clock.Fake, *gateLog) {
	t.Helper()
	cfg, clk := PipelineConfig(t, NewScriptQueue(t), nil)
	log := &gateLog{}
	cfg.Logf = log.logf
	if tune != nil {
		tune(&cfg)
	}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, cfg, clk, log
}

func writeList(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// statusText is `foreman status` against the daemon's API over this App.
func statusText(t *testing.T, a *app.App, cfg app.Config, clk clock.Clock) string {
	t.Helper()
	home := testkit.ShortDir(t, "pg")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	src := a.StatusViews(cfg, home) // what the daemon serves status from
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, ln, src.Handler()) }()
	defer func() { cancel(); <-done }()
	var out bytes.Buffer
	if err := client.Status(context.Background(), home, clk, time.UTC, stages.ProcAlive, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// TestPrivacyGateRunIsRecorded: every push through the composed gate leaves a
// record with counts only, and status shows the last one per project (D-692).
func TestPrivacyGateRunIsRecorded(t *testing.T) {
	t.Parallel()
	a, cfg, clk, log := composeGated(t, nil)
	if got := statusText(t, a, cfg, clk); !strings.Contains(got, "隐私门禁\n  p：没有运行记录") {
		t.Errorf("status before any run:\n%s", got)
	}
	writeList(t, app.TermsPath(cfg.Home), "# c\nzebrafish\nquokka\nnumbat\n")
	writeList(t, app.ProjectTermsPath(cfg.Home, "p"), "axolotl\nwombat\n")
	if err := commitAndPush(t, a, "r1", map[string]string{"a.txt": "one\n"}); err != nil {
		t.Fatal(err)
	}
	head, err := exec.Command("git", "-C", a.Integ.Path, "rev-parse", "foreman/r1").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`^privacy gate: project=p requirement=r1 step= commit=` + strings.TrimSpace(string(head)) +
		` result=clean version=v\d+\.\d+\.\d+ global_words=3 project_words=2 rules=word-lists duration=\S+$`)
	if !want.MatchString(log.last()) {
		t.Errorf("clean record = %q", log.last())
	}
	got := statusText(t, a, cfg, clk)
	at := clk.Now().Local().Format("2006-01-02 15:04 -0700")
	for _, w := range []string{"隐私门禁\n  p：上次运行 " + at, "通过", "全局词 3 个", "项目词 2 个", "内置规则+词表"} {
		if !strings.Contains(got, w) {
			t.Errorf("status lacks %q:\n%s", w, got)
		}
	}

	if err := commitAndPush(t, a, "r2", map[string]string{"a.txt": "an axolotl\n"}); err == nil {
		t.Fatal("push with a listed word accepted")
	}
	if l := log.last(); !strings.Contains(l, "requirement=r2 ") || !strings.Contains(l, "result=refused") {
		t.Errorf("refused record = %q", l)
	}
	got = statusText(t, a, cfg, clk)
	if !strings.Contains(got, "拒绝") {
		t.Errorf("status after a refusal:\n%s", got)
	}
	for _, word := range []string{"zebrafish", "axolotl", "wombat"} {
		if strings.Contains(strings.Join(log.lines, "\n")+got, word) {
			t.Errorf("a listed word is in the record or status: %s", word)
		}
	}

	// The global list gone is a gate error, and is recorded too.
	if err := os.Remove(app.TermsPath(cfg.Home)); err != nil {
		t.Fatal(err)
	}
	if err := commitAndPush(t, a, "r3", map[string]string{"a.txt": "three\n"}); err == nil {
		t.Fatal("push without the global list accepted")
	}
	if l := log.last(); !strings.Contains(l, "requirement=r3 ") || !strings.Contains(l, "result=error") || !strings.Contains(l, "rules=not-run") {
		t.Errorf("error record = %q", l)
	}
	if got := statusText(t, a, cfg, clk); !strings.Contains(got, "结果出错，未扫描") {
		t.Errorf("status after a gate that never scanned:\n%s", got)
	}
}

// TestPrivacyGateRequiredListMissingRefuses: a project that declares its list
// (require_terms) is refused while the list is missing or has no word.
func TestPrivacyGateRequiredListMissingRefuses(t *testing.T) {
	t.Parallel()
	a, cfg, _, log := composeGated(t, func(c *app.Config) { c.RequireTerms = true })
	list := app.ProjectTermsPath(cfg.Home, "p")
	for i, state := range []string{"missing", "comments"} {
		if state == "missing" {
			if err := os.Remove(list); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		} else {
			writeList(t, list, "# nothing yet\n")
		}
		err := commitAndPush(t, a, fmt.Sprintf("r%d", i), map[string]string{"a.txt": "one\n"})
		if err == nil || !strings.Contains(err.Error(), "require_terms") || !strings.Contains(err.Error(), "p.terms.txt") || strings.Contains(err.Error(), cfg.Home) {
			t.Errorf("%s list: %v", state, err)
		}
		if !strings.Contains(log.last(), "result=error") {
			t.Errorf("%s list record = %q", state, log.last())
		}
	}
	writeList(t, list, "axolotl\n")
	if err := commitAndPush(t, a, "r9", map[string]string{"a.txt": "one\n"}); err != nil {
		t.Errorf("filled list: %v", err)
	}
}

// TestPrivacyGatePanicFailsClosed: a panic under the library call is a gate
// error; nothing is pushed and the daemon goes on. The approved-image callback
// is the one hook the library calls, so it stands in for a library fault.
func TestPrivacyGatePanicFailsClosed(t *testing.T) {
	t.Parallel()
	var boom sync.Map
	a, _, _, log := composeGated(t, func(c *app.Config) {
		c.CILive = func(string) schema.Project {
			if _, ok := boom.Load("on"); ok {
				panic("secret-value-in-panic")
			}
			return schema.Project{}
		}
	})
	boom.Store("on", true)
	err := commitAndPush(t, a, "r1", map[string]string{"a.txt": "one\n"})
	if err == nil || !strings.Contains(err.Error(), "panic") || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("err = %v", err)
	}
	if out, _ := exec.Command("git", "-C", a.Integ.Path, "ls-remote", "--heads", "origin", "foreman/r1").Output(); len(out) != 0 {
		t.Errorf("pushed despite the panic: %s", out)
	}
	if !strings.Contains(log.last(), "result=error") {
		t.Errorf("record = %q", log.last())
	}
	boom.Delete("on")
	if err := commitAndPush(t, a, "r2", map[string]string{"a.txt": "two\n"}); err != nil {
		t.Errorf("next push: %v", err)
	}
}

// TestPrivacyGateTimeoutFailsClosed: a scan that does not return within its
// time limit refuses the push.
func TestPrivacyGateTimeoutFailsClosed(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var block, entered chan struct{}
	a, _, clk, log := composeGated(t, func(c *app.Config) {
		c.CILive = func(string) schema.Project {
			mu.Lock()
			b, e := block, entered
			entered = nil
			mu.Unlock()
			if e != nil {
				close(e)
			}
			if b != nil {
				<-b
			}
			return schema.Project{}
		}
	})
	mu.Lock()
	block, entered = make(chan struct{}), make(chan struct{})
	in := entered
	mu.Unlock()
	defer close(block)
	done := make(chan error, 1)
	go func() { done <- commitAndPush(t, a, "r1", map[string]string{"a.txt": "one\n"}) }()
	<-in
	clk.Advance(time.Hour)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "time limit") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(log.last(), "result=error") {
		t.Errorf("record = %q", log.last())
	}
}

// test:gate-hidden-secrets-never-pushed (D-708): through the composed gate, a
// token in a file named like an image and an emptied global list both keep the
// branch off the remote.
func TestGateHiddenSecretsNeverPushed(t *testing.T) {
	t.Parallel()
	a, cfg, _, log := composeGated(t, nil)
	_, secret := testkit.FakeSecret()
	token := "gh" + "p_" + strings.NewReplacer("-", "a", "_", "b").Replace(secret[len(secret)-38:len(secret)-2])
	onRemote := func(req string) bool {
		return exec.Command("git", "--git-dir", cfg.Remote, "rev-parse", "--verify", "-q", "refs/heads/foreman/"+req).Run() == nil
	}
	err := commitAndPush(t, a, "r1", map[string]string{"logo.png": "\x00\x00" + token + "\x00"})
	if err == nil || !strings.Contains(err.Error(), "logo.png") || onRemote("r1") {
		t.Errorf("a token in an image name: err %v, on the remote %v", err, onRemote("r1"))
	}
	writeList(t, app.TermsPath(cfg.Home), "# emptied\n")
	err = commitAndPush(t, a, "r2", map[string]string{"a.txt": "two\n"})
	if err == nil || !strings.Contains(err.Error(), "config/sensitive-terms.txt") || onRemote("r2") {
		t.Errorf("an empty global list: err %v, on the remote %v", err, onRemote("r2"))
	}
	if l := log.last(); !strings.Contains(l, "result=error") || !strings.Contains(l, "rules=not-run") {
		t.Errorf("record = %q", l)
	}
}
