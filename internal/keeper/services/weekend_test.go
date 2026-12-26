package services_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

const weekendBase = `[services.svc]
way = "host"
repo = "acme/app"
build = ["sh", "-c", "echo built >> \"$0\"; exit 1", "MARKER"]
artifacts = ["bin"]
run = ["./bin/app"]
deploy = "auto"
`

// ownerWindows are the lines that keep a New York window open over the weekend.
const ownerWindows = `deploy_window = "16:30-09:00"
deploy_zone = "America/New_York"
deploy_window_weekend = "00:00-24:00"
`

func weekendService(t *testing.T, lines string) *services.Service {
	t.Helper()
	m, err := services.Parse("/h", weekendBase+lines)
	if err != nil {
		t.Fatal(err)
	}
	return m["svc"]
}

func zoneTime(t *testing.T, zone string) func(month time.Month, day, hour, min int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	return func(month time.Month, day, hour, min int) time.Time {
		year := 2026
		if month < time.July {
			year = 2027
		}
		return time.Date(year, month, day, hour, min, 0, 0, loc)
	}
}

// test:services-weekend-window-joins-weekdays (D-639): 2026-12-18 is a Friday.
// From its evening opening the window stays open over the weekend until Monday
// 09:00 New York; Monday's working hours are closed.
func TestServicesWeekendWindowJoinsWeekdays(t *testing.T) {
	t.Parallel()
	ny := zoneTime(t, "America/New_York")
	s := weekendService(t, ownerWindows)
	for at := ny(12, 18, 16, 30); at.Before(ny(12, 21, 9, 0)); at = at.Add(time.Minute) {
		if !s.InWindow(at) {
			t.Fatalf("closed at %s", at)
		}
	}
	for _, at := range []time.Time{ny(12, 18, 9, 0), ny(12, 18, 16, 29), ny(12, 21, 9, 0), ny(12, 21, 16, 29)} {
		if s.InWindow(at) {
			t.Errorf("open at %s", at)
		}
	}
	// The weekend range replaces the daily one by the calendar day of the moment.
	utc := zoneTime(t, "UTC")
	n := weekendService(t, "deploy_window = \"22:00-06:00\"\ndeploy_zone = \"UTC\"\ndeploy_window_weekend = \"10:00-12:00\"\n")
	for _, tc := range []struct {
		at time.Time
		in bool
	}{{utc(12, 18, 23, 0), true}, {utc(12, 19, 2, 0), false}, {utc(12, 19, 11, 0), true}, {utc(12, 19, 23, 0), false}, {utc(12, 21, 2, 0), true}} {
		if n.InWindow(tc.at) != tc.in {
			t.Errorf("narrow weekend at %s: in = %v, want %v", tc.at, !tc.in, tc.in)
		}
	}
}

// test:services-weekend-window-next-opening (D-639): the opening is where the
// window really went from closed to open, and the text names both ranges.
func TestServicesWeekendWindowNextOpening(t *testing.T) {
	t.Parallel()
	ny := zoneTime(t, "America/New_York")
	s := weekendService(t, ownerWindows)
	for _, tc := range []struct {
		name      string
		now, want time.Time
	}{
		{"Friday, closed", ny(12, 18, 12, 0), ny(12, 18, 16, 30)},
		{"Friday, open", ny(12, 18, 23, 0), ny(12, 18, 16, 30)},
		{"Saturday", ny(12, 19, 12, 0), ny(12, 18, 16, 30)},
		{"Sunday after 16:30", ny(12, 20, 20, 0), ny(12, 18, 16, 30)},
		{"Monday, open", ny(12, 21, 8, 59), ny(12, 18, 16, 30)},
		{"Monday, closed", ny(12, 21, 9, 0), ny(12, 21, 16, 30)},
		{"Monday evening", ny(12, 21, 20, 0), ny(12, 21, 16, 30)},
	} {
		if got, ok := s.WindowStart(tc.now.In(time.UTC)); !ok || !got.Equal(tc.want) {
			t.Errorf("%s: %v %v, want %v", tc.name, got, ok, tc.want)
		}
	}
	local := time.FixedZone("+08", 8*3600)
	const ranges = "16:30-09:00，周末 00:00-24:00 America/New_York，"
	for name, tc := range map[string]struct {
		now  time.Time
		want string
	}{
		"Friday": {ny(12, 18, 12, 0), ranges + "本地 05:30 开"},
		"Monday": {ny(12, 21, 12, 0), ranges + "本地 05:30 开"},
		// inside the weekend the next opening is after Monday's working hours
		"Saturday": {ny(12, 19, 12, 0), ranges + "本地 12-22 05:30 开"},
		"Sunday":   {ny(12, 20, 12, 0), ranges + "本地 12-22 05:30 开"},
	} {
		if got := s.WindowText(tc.now.In(local)); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	utc := zoneTime(t, "UTC")
	n := weekendService(t, "deploy_window = \"22:00-23:00\"\ndeploy_zone = \"UTC\"\ndeploy_window_weekend = \"09:00-10:00\"\n")
	if got, want := n.WindowText(utc(12, 20, 10, 30)), "22:00-23:00，周末 09:00-10:00 UTC，本地 12-21 22:00 开"; got != want {
		t.Errorf("more than a day away: %q, want %q", got, want)
	}
	if got, _ := n.WindowStart(utc(12, 19, 12, 0)); !got.Equal(utc(12, 20, 9, 0)) {
		t.Errorf("Saturday after the weekend range: %v", got)
	}
}

// test:services-weekend-window-dst (D-639): the clocks change on a weekend in
// New York (2026-11-01 back, 2027-03-14 forward); the window stays open.
func TestServicesWeekendWindowDst(t *testing.T) {
	t.Parallel()
	ny := zoneTime(t, "America/New_York")
	s := weekendService(t, ownerWindows)
	for _, w := range []struct{ from, to time.Time }{
		{ny(10, 30, 16, 30), ny(11, 2, 9, 0)},
		{ny(3, 12, 16, 30), ny(3, 15, 9, 0)},
	} {
		for at := w.from; at.Before(w.to); at = at.Add(time.Minute) {
			if !s.InWindow(at) {
				t.Fatalf("closed at %s", at)
			}
		}
		if got, _ := s.WindowStart(w.to.Add(-time.Minute)); !got.Equal(w.from) {
			t.Errorf("opening before %s: %v, want %v", w.to, got, w.from)
		}
		if s.InWindow(w.to) {
			t.Errorf("open at %s", w.to)
		}
	}
}

// test:services-weekend-window-validated (D-639): the key needs deploy_window,
// only its end may be 24:00, external services have none, and the AI may
// propose it like deploy_window.
func TestServicesWeekendWindowValidated(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ lines, want string }{
		"no daily window":  {"deploy_window_weekend = \"00:00-24:00\"\n", "deploy_window_weekend needs deploy_window"},
		"not a range":      {"deploy_window = \"01:00-02:00\"\ndeploy_window_weekend = \"all\"\n", "deploy_window_weekend"},
		"empty":            {"deploy_window = \"01:00-02:00\"\ndeploy_window_weekend = \"00:00-00:00\"\n", "is empty"},
		"24:00 as start":   {"deploy_window = \"01:00-02:00\"\ndeploy_window_weekend = \"24:00-02:00\"\n", "not HH:MM"},
		"24:00 on a daily": {"deploy_window = \"00:00-24:00\"\n", "not HH:MM"},
	} {
		if _, err := services.Parse("/h", weekendBase+tc.lines); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	ext := "[services.o]\nway = \"external\"\nrun = [\"x\"]\ndeploy_window_weekend = \"00:00-24:00\"\n"
	if _, err := services.Parse("/h", ext); err == nil || !strings.Contains(err.Error(), "external service: deploy_window_weekend") {
		t.Errorf("external: %v", err)
	}
	before := weekendBase + "deploy_window = \"01:00-02:00\"\n"
	e := services.Edit{Service: "svc", Key: "deploy_window_weekend", Value: "00:00-24:00", Reason: "r"}
	after, err := services.ApplyEdit(before, e)
	if err == nil {
		err = services.CheckEdit("/h", before, after, e)
	}
	if err != nil || !strings.Contains(after, `deploy_window_weekend = "00:00-24:00"`) {
		t.Errorf("proposed edit: %v\n%s", err, after)
	}
}

// test:keeper-deploys-in-weekend-window (D-639): from services.toml through the
// keeper's round: a merge on Friday noon waits, saying when; on Saturday noon,
// outside the daily window, the keeper starts the build.
func TestKeeperDeploysInWeekendWindow(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home, remote, marker := filepath.Join(base, "home"), filepath.Join(base, "remote"), filepath.Join(base, "built")
	testkit.Mkdir(t, remote)
	testkit.Git(t, remote, "init", "-q", "-b", "main")
	testkit.WriteFile(t, filepath.Join(remote, "mise.toml"), "[tools]\n")
	testkit.Git(t, remote, "add", "-A")
	testkit.Git(t, remote, "commit", "-q", "-m", "app")
	mise := filepath.Join(base, "mise")
	syscall.ForkLock.RLock() // no fork may inherit the write descriptor
	testkit.WriteFileMode(t, mise, "#!/bin/sh\nshift 2\nexec \"$@\"\n", 0o755)
	syscall.ForkLock.RUnlock()

	m, err := services.Parse(home, strings.Replace(weekendBase, "MARKER", marker, 1)+ownerWindows)
	if err != nil {
		t.Fatal(err)
	}
	ny := zoneTime(t, "America/New_York")
	local := time.FixedZone("+08", 8*3600)
	clk := clock.NewFake(ny(12, 18, 12, 0).In(local))
	sup := &supervise.Supervisor{Clock: clk, Pause: func(time.Duration) {}}
	dep := &deploy.Deployer{Home: home, Clock: clk, Sup: sup, Mise: mise,
		Notify: func(string) {},
		Fetch: func(_ context.Context, _, dir string) error {
			if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
				testkit.Mkdir(t, filepath.Dir(dir))
				testkit.Git(t, filepath.Dir(dir), "clone", "-q", "--no-checkout", remote, dir)
			}
			return nil
		}}
	k := &deploy.Keeper{Home: home, Clock: clk, Dep: dep, Sup: sup, Notify: func(string) {},
		Services: func() (map[string]*services.Service, error) { return m, nil }}
	if err := deploy.Enqueue(home, deploy.Request{ID: "m1", Repo: "acme/app", Files: []string{"a.go"}}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	const want = "部署等待中：不在部署窗口（16:30-09:00，周末 00:00-24:00 America/New_York，本地 05:30 开）"
	if got := deploy.StatusText(home, m, ""); !strings.Contains(got, want) {
		t.Fatalf("status lacks %q: %q", want, got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("built outside the window")
	}
	clk.Advance(24 * time.Hour) // Saturday 12:00 New York
	if err := k.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("not built in the weekend window: %v\n%s", err, deploy.StatusText(home, m, ""))
	}
}
