// Package wincap lets a sandboxed requirement window use a capability the
// sandbox withholds (D-426): the window asks foremand, foremand runs the
// capability outside the sandbox where the credentials are, and only the
// result goes back. What a project's windows may do is decided here, from the
// project's configuration, and every call is audited without its text.
package wincap

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Outcomes of an audited call.
const (
	OutcomeOK                = "ok"
	OutcomeDisabled          = "disabled"
	OutcomeUnknownWindow     = "unknown_window"
	OutcomeUnknownCapability = "unknown_capability"
	OutcomeTooLarge          = "too_large"
	OutcomeRateLimited       = "rate_limited"
	OutcomeDailyLimited      = "daily_limited"
	OutcomeBusy              = "busy"
	OutcomeBlocked           = "blocked"
	OutcomeTimeout           = "timeout"
	OutcomeError             = "error"
)

// Policy is what one project allows of one capability.
type Policy struct {
	Enabled       bool
	MaxInputBytes int
	Timeout       time.Duration
	PerHour       int
	PerDay        int // 0: no daily limit
}

// Run is a capability: arg is an optional setting (for agy, the model),
// input the text the window sent.
type Run func(ctx context.Context, arg, input string) (string, error)

// Local is a capability that sends nothing outside and holds no credential,
// such as filing a config proposal for the owner to judge (D-727): it gets no
// policy, send check or quota, but the caller's window and project.
type Local func(ctx context.Context, window, project, input string) (string, error)

// Request is one call from a window.
type Request struct {
	Window     string
	Capability string
	Arg        string
	Input      string
}

// Record is one audit entry: sizes, time and outcome, never the text.
type Record struct {
	Window, Project, Capability string
	InputBytes, OutputBytes     int
	Duration                    time.Duration
	Outcome                     string
}

// String renders the record as one key=value line.
func (r Record) String() string {
	return fmt.Sprintf("window=%s project=%s capability=%s input_bytes=%d output_bytes=%d duration_ms=%d outcome=%s",
		r.Window, r.Project, r.Capability, r.InputBytes, r.OutputBytes, r.Duration.Milliseconds(), r.Outcome)
}

// Broker runs the calls. Project maps a window to its project through the
// window registry; Policy reads the project's current configuration at each call
// (false: no such project); Caps are the capabilities by name; Audit receives
// every call, refused or not.
type Broker struct {
	Clock   clock.Clock
	Project func(window string) (string, error)
	Policy  func(project, capability string) (Policy, bool)
	Caps    map[string]Run
	Local   map[string]Local
	Audit   func(Record)
	// Check looks at everything a call would send before it is sent (D-711);
	// its error text is for the window and names kinds, never values. Without
	// it nothing runs.
	Check func(project, capability, text string) error
	// Usage is the file that keeps the executed calls over a restart; "" keeps
	// them in memory only.
	Usage string

	mu    sync.Mutex
	calls map[string][]time.Time // executed calls of the last day, by project and capability
	busy  int
}

// Call checks the request against its project's policy and runs it. The error
// text is for the window and names the owner's action where there is one.
func (b *Broker) Call(ctx context.Context, q Request) (string, error) {
	start := b.Clock.Now()
	rec := Record{Window: q.Window, Capability: q.Capability, InputBytes: len(q.Input)}
	out, err := b.call(ctx, q, &rec)
	rec.Duration = b.Clock.Now().Sub(start)
	rec.OutputBytes = len(out)
	if b.Audit != nil {
		b.Audit(rec)
	}
	return out, err
}

func (b *Broker) call(ctx context.Context, q Request, rec *Record) (string, error) {
	project, err := b.Project(q.Window)
	if err != nil {
		rec.Outcome = OutcomeUnknownWindow
		return "", err
	}
	rec.Project = project
	if own, ok := b.Local[q.Capability]; ok {
		out, err := own(ctx, q.Window, project, q.Input)
		rec.Outcome = OutcomeOK
		if err != nil {
			rec.Outcome = OutcomeError
		}
		return out, err
	}
	run, ok := b.Caps[q.Capability]
	if !ok {
		rec.Outcome = OutcomeUnknownCapability
		return "", fmt.Errorf("没有能力 %q", q.Capability)
	}
	p, ok := b.Policy(project, q.Capability)
	switch {
	case !ok || !p.Enabled:
		rec.Outcome = OutcomeDisabled
		return "", fmt.Errorf("项目 %s 没有开启 %s（owner 动作：在该项目配置的 [window] 里设 %s_enabled = true）", project, q.Capability, q.Capability)
	case len(q.Input) > p.MaxInputBytes:
		rec.Outcome = OutcomeTooLarge
		return "", fmt.Errorf("提示词 %d 字节，超过项目 %s 的上限 %d（%s_max_prompt_bytes）", len(q.Input), project, p.MaxInputBytes, q.Capability)
	}
	if q.Arg != "" && !argPattern().MatchString(q.Arg) {
		rec.Outcome = OutcomeBlocked
		return "", errors.New("模型名只能用字母、数字、点、横线、下划线、空格和括号，以字母或数字开头，最多 64 字节；没有发送")
	}
	if err := b.check(project, q); err != nil {
		rec.Outcome = OutcomeBlocked
		return "", err
	}
	release, err := b.admit(project, q.Capability, p, rec)
	if err != nil {
		return "", err
	}
	defer release()
	tctx, cancel := clock.WithTimeout(ctx, b.Clock, p.Timeout)
	defer cancel()
	out, err := run(tctx, q.Arg, q.Input)
	switch {
	case err == nil:
		rec.Outcome = OutcomeOK
		return out, nil
	case errors.Is(context.Cause(tctx), context.DeadlineExceeded):
		rec.Outcome = OutcomeTimeout
		return "", fmt.Errorf("%s 超过时限 %s（%s_timeout），已终止", q.Capability, p.Timeout, q.Capability)
	}
	rec.Outcome = OutcomeError
	return "", err
}

func (b *Broker) check(project string, q Request) error {
	if b.Check == nil {
		return errors.New("没有配置发送前检查，什么都没有发送")
	}
	text := q.Input
	if q.Arg != "" {
		text = q.Arg + "\n" + text // the argument leaves the machine too
	}
	return b.Check(project, q.Capability, text)
}

// argPattern is what a capability's setting may be: it ends up as an argument of
// a process, so it is a short plain name and no carrier of text (D-711).
func argPattern() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._() -]{0,63}$`) }
