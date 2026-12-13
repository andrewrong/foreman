// Package retry keeps the schedule of a service whose deploy failed before
// the switch (D-415): what is persisted, when the next try is due, when the
// owner windows are told, and what `foreman status` says about it. It knows
// nothing of how a deploy is made; the keeper hands it the outcomes and a
// function that tries again.
package retry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// A deploy that failed before the switch leaves the service on its old
// version, behind what was merged. Nothing else retries it (the next merge is
// the next try), so the keeper does (D-415): a failure that retrying can fix
// (the source could not be fetched) is tried again after 5m, 15m, 1h and then
// hourly for GiveUp; one that it cannot (build, test, migrate) is not
// retried but is told to the owner at once with the command to run.
const (
	// GiveUp is how long after the first failure the keeper keeps retrying.
	GiveUp = 24 * time.Hour
	// EscalateAfter is the number of failed tries after which the owner windows
	// are told (DeployFailed), and the failure is shown in status as "gave up
	// soon". A permanent failure is told at the first one.
	EscalateAfter = 3
)

// Report is what the keeper tells the owner windows (through
// Tracker.Tell) about a service that stays behind its merged target.
type Report struct {
	Service, Repo, Reason string
	// Command is what the owner runs to deploy by hand.
	Command string
	// Since is when the first failed try of this run of failures was made;
	// foremand dedupes on it.
	Since    time.Time
	Attempts int
	// Permanent: retrying cannot fix it, so the keeper does not.
	Permanent bool
}

// failure is <service dir>/run/deployfail.json: the retry schedule outlives a
// keeper restart, and `foreman status` reads it.
type failure struct {
	Since    time.Time `json:"since"`
	At       time.Time `json:"at"`
	Next     time.Time `json:"next,omitzero"`
	Attempts int       `json:"attempts"`
	Reason   string    `json:"reason"`
	To       string    `json:"to,omitempty"`
	// Permanent: not retried. GaveUp: the retries ran out. Told: the owner
	// windows were told (DeployFailed returned nil).
	Permanent bool `json:"permanent,omitempty"`
	GaveUp    bool `json:"gave_up,omitempty"`
	Told      bool `json:"told,omitempty"`
}

func failPath(s *services.Service) string { return filepath.Join(s.Dir, "run", "deployfail.json") }

func readFailure(s *services.Service) (failure, bool) {
	var f failure
	raw, err := os.ReadFile(failPath(s))
	if err != nil || json.Unmarshal(raw, &f) != nil {
		return f, false
	}
	return f, true
}

func saveFailure(s *services.Service, f failure) {
	_ = os.MkdirAll(filepath.Dir(failPath(s)), 0o700)
	raw, _ := json.Marshal(f)
	_ = os.WriteFile(failPath(s), raw, 0o600)
}

func clearFailure(s *services.Service) { _ = os.Remove(failPath(s)) }

// deployCommand is what the owner runs to deploy s by hand.
func Command(s *services.Service) string { return "foreman deploy " + s.Name }

// backoff is the wait after the n-th failed try (n counts from 1).
func backoff(n int) time.Duration {
	switch n {
	case 1:
		return 5 * time.Minute
	case 2:
		return 15 * time.Minute
	}
	return time.Hour
}

// FetchError marks a failure to get the source: the network, not the code.
type FetchError struct{ Err error }

func (e *FetchError) Error() string { return e.Err.Error() }
func (e *FetchError) Unwrap() error { return e.Err }

// IsFetch reports whether err is a FetchError: a retry can fix it.
func IsFetch(err error) bool {
	var fe *FetchError
	return errors.As(err, &fe)
}

// Outcome is what one deploy of a service came to, as the retry state sees it.
type Outcome struct {
	// Switching: the switch is still to come, so the state stays as it is.
	Switching bool
	// Failed: the deploy failed before the switch (the old version still runs);
	// Transient: a retry can fix it. Every other outcome (deployed, already
	// current, held, waiting for the gate) is not a failure.
	Failed, Transient bool
	Reason, To        string
}

// Tracker applies outcomes to the persisted state and makes the retries.
type Tracker struct {
	Clock  clock.Clock
	Notify func(format string, a ...any)
	// Tell reports a failure to the owner windows (nil: not told); a non-nil
	// error is repeated at the next Poll.
	Tell func(context.Context, Report) error
	// Redeploy tries s again and feeds the outcome back to Track.
	Redeploy func(context.Context, *services.Service)
}

// Track is the one place where a deploy's outcome changes the retry state of
// its service: a failure before the switch is recorded and scheduled; any
// other outcome means the service is no longer in that failure and ends it.
func (t *Tracker) Track(ctx context.Context, s *services.Service, o Outcome) {
	switch {
	case o.Switching:
	case o.Failed:
		t.failed(ctx, s, o)
	default:
		clearFailure(s)
	}
}

func (t *Tracker) failed(ctx context.Context, s *services.Service, o Outcome) {
	now := t.Clock.Now()
	f, _ := readFailure(s)
	if f.Since.IsZero() {
		f.Since = now
	}
	f.Attempts++
	f.At, f.Reason, f.To, f.Permanent, f.Next = now, o.Reason, o.To, !o.Transient, time.Time{}
	if o.Transient {
		if d := backoff(f.Attempts); now.Add(d).After(f.Since.Add(GiveUp)) {
			if !f.GaveUp {
				f.GaveUp = true
				t.Notify("服务 %s 部署反复失败（%s），已不再自动重试；网络恢复后执行：%s", s.Name, o.Reason, Command(s))
			}
		} else {
			f.Next = now.Add(d)
		}
	}
	t.escalate(ctx, s, &f)
	saveFailure(s, f)
}

// escalate tells the owner windows once the failure is permanent, has lasted
// EscalateAfter tries or the retries ran out.
func (t *Tracker) escalate(ctx context.Context, s *services.Service, f *failure) {
	if f.Told || t.Tell == nil || !(f.Permanent || f.GaveUp || f.Attempts >= EscalateAfter) {
		return
	}
	err := t.Tell(ctx, Report{Service: s.Name, Repo: s.Repo, Reason: f.Reason, Command: Command(s),
		Since: f.Since, Attempts: f.Attempts, Permanent: f.Permanent})
	f.Told = err == nil
}

// Poll makes the retries that are due, and repeats an escalation that did not
// get through.
func (t *Tracker) Poll(ctx context.Context, m map[string]*services.Service) {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s := m[n]
		f, ok := readFailure(s)
		if !ok {
			continue
		}
		if !f.Told {
			t.escalate(ctx, s, &f)
			if f.Told {
				saveFailure(s, f)
			}
		}
		if !f.Next.IsZero() && !t.Clock.Now().Before(f.Next) {
			t.Redeploy(ctx, s)
		}
	}
}

// Pending reports whether s has a failed deploy on record.
func Pending(s *services.Service) bool { _, ok := readFailure(s); return ok }

// Switched reports a failed deploy on record whose version is the one now
// current: the retry switched and its record is not written yet (D-417).
func Switched(s *services.Service, current string) bool {
	f, ok := readFailure(s)
	return ok && f.To != "" && f.To == current
}

// Text is the status words for a service that is behind because its last
// deploy failed, "" when it is not.
func Text(s *services.Service) string {
	f, ok := readFailure(s)
	if !ok {
		return ""
	}
	t := fmt.Sprintf("部署失败 %s %s", f.At.Local().Format("01-02 15:04"), f.Reason)
	switch {
	case f.Permanent:
		t += "；不会自动重试，修复后执行：" + Command(s)
	case f.GaveUp:
		t += "；已不再自动重试，可执行：" + Command(s)
	case !f.Next.IsZero():
		t += fmt.Sprintf("；下次重试 %s", f.Next.Local().Format("15:04"))
	}
	return t
}
