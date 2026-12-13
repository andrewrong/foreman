package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// A deploy that failed before the switch leaves the service on its old
// version, behind what was merged. Nothing else retries it (the next merge is
// the next try), so the keeper does (D-415): a failure that retrying can fix
// (the source could not be fetched) is tried again after 5m, 15m, 1h and then
// hourly for RetryGiveUp; one that it cannot (build, test, migrate) is not
// retried but is told to the owner at once with the command to run.
const (
	// RetryGiveUp is how long after the first failure the keeper keeps retrying.
	RetryGiveUp = 24 * time.Hour
	// EscalateAfter is the number of failed tries after which the owner windows
	// are told (DeployFailed), and the failure is shown in status as "gave up
	// soon". A permanent failure is told at the first one.
	EscalateAfter = 3
)

// DeployFailure is what the keeper tells the owner windows (through
// Keeper.DeployFailed) about a service that stays behind its merged target.
type DeployFailure struct {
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
func deployCommand(s *services.Service) string { return "foreman deploy " + s.Name }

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

// fetchError marks a failure to get the source: the network, not the code.
type fetchError struct{ err error }

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

// trackFailure is the one place where a deploy's result changes the retry
// state of its service: a failure before the switch is recorded and
// scheduled; any other outcome (deployed, already current, held, waiting for
// the gate) means the service is no longer in that failure and ends it.
func (k *Keeper) trackFailure(ctx context.Context, s *services.Service, r Result) {
	switch {
	case r.Result == ResultDraining:
		return // its switch is still to come
	case r.Result == ResultFailed && r.NotSwitched:
		k.failed(ctx, s, r)
	default:
		clearFailure(s)
	}
}

func (k *Keeper) failed(ctx context.Context, s *services.Service, r Result) {
	now := k.Clock.Now()
	f, _ := readFailure(s)
	if f.Since.IsZero() {
		f.Since = now
	}
	f.Attempts++
	f.At, f.Reason, f.To, f.Permanent, f.Next = now, r.Detail, r.To, !r.Transient, time.Time{}
	if r.Transient {
		if d := backoff(f.Attempts); now.Add(d).After(f.Since.Add(RetryGiveUp)) {
			if !f.GaveUp {
				f.GaveUp = true
				k.notify("服务 %s 部署反复失败（%s），已不再自动重试；网络恢复后执行：%s", s.Name, r.Detail, deployCommand(s))
			}
		} else {
			f.Next = now.Add(d)
		}
	}
	k.escalate(ctx, s, &f)
	saveFailure(s, f)
}

// escalate tells the owner windows once the failure is permanent, has lasted
// EscalateAfter tries or the retries ran out. A failed call is made again at
// the next poll.
func (k *Keeper) escalate(ctx context.Context, s *services.Service, f *failure) {
	if f.Told || k.DeployFailed == nil || !(f.Permanent || f.GaveUp || f.Attempts >= EscalateAfter) {
		return
	}
	err := k.DeployFailed(ctx, DeployFailure{Service: s.Name, Repo: s.Repo, Reason: f.Reason, Command: deployCommand(s),
		Since: f.Since, Attempts: f.Attempts, Permanent: f.Permanent})
	f.Told = err == nil
}

// retryFailed makes the retries that are due, and repeats an escalation that
// did not get through.
func (k *Keeper) retryFailed(ctx context.Context, m map[string]*services.Service) {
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
		if was := f.Told; !was {
			k.escalate(ctx, s, &f)
			if f.Told {
				saveFailure(s, f)
			}
		}
		if !f.Next.IsZero() && !k.Clock.Now().Before(f.Next) {
			k.after(ctx, k.Dep.Deploy(ctx, []*services.Service{s}, "", false), m)
		}
	}
}

// failureText is the status words for a service that is behind because its
// last deploy failed, "" when it is not.
func failureText(s *services.Service) string {
	f, ok := readFailure(s)
	if !ok {
		return ""
	}
	t := fmt.Sprintf("部署失败 %s %s", f.At.Local().Format("01-02 15:04"), f.Reason)
	switch {
	case f.Permanent:
		t += "；不会自动重试，修复后执行：" + deployCommand(s)
	case f.GaveUp:
		t += "；已不再自动重试，可执行：" + deployCommand(s)
	case !f.Next.IsZero():
		t += fmt.Sprintf("；下次重试 %s", f.Next.Local().Format("15:04"))
	}
	return t
}
