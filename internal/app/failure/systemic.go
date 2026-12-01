package failure

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// Systemic failures (D-141 4). One Run failing says little; two different
// Runs failing with the same failure signature (D-138) within a few minutes
// say that something under all of them is broken, like the 2026-11-30 16:29
// launch failure that went unnoticed for an hour and a half. The owner gets
// one message per signature. Nothing is halted: this only reports, and it
// leaves /health, the breaker and dispatch alone.
const (
	systemicWindow = 10 * time.Minute // failures this close together count as one incident
	systemicQuiet  = time.Hour        // a notified signature is quiet this long before it may notify again
	systemicRuns   = 2                // distinct Runs that make an incident
	maxExcerpt     = 300              // runes of the last error put in the message
	maxErrLine     = 200              // runes of one error line in the message
)

// Systemic finds failure signatures that several Runs share.
type Systemic struct {
	// Send delivers the message to the owner (the notify path); nil keeps it
	// to the log.
	Send func(ctx context.Context, text string) error
	Logf func(format string, args ...any)

	wg       sync.WaitGroup // sends in flight
	mu       sync.Mutex
	recent   map[string][]sched.RunFailure // signature -> failures inside the window, one per Run
	lastSeen map[string]time.Time          // signature -> its latest failure
	notified map[string]bool
	tickSeen map[string]bool // step + signature already reported (D-149)
}

// Wait blocks until the notices sent so far are delivered (tests, shutdown).
func (s *Systemic) Wait() { s.wg.Wait() }

// Observe is sched.RunWatch.Failed. The notice goes out in the background: a
// slow Telegram must not hold up the scheduler's Tick.
func (s *Systemic) Observe(ctx context.Context, f sched.RunFailure) {
	text, handled := s.recordTickError(f)
	if !handled {
		text = s.record(f)
	}
	if text == "" {
		return
	}
	if s.Send == nil {
		s.logf("systemic failure (not sent, notify is off): %s", text)
		return
	}
	ctx = context.WithoutCancel(ctx) // the Tick that saw the failure may end before the send does
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := s.Send(ctx, text); err != nil {
			s.logf("systemic failure notice not sent: %v", err)
		}
	}()
}

func (s *Systemic) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// record notes f and returns the message to send when f completes an incident
// that was not reported yet.
func (s *Systemic) record(f sched.RunFailure) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recent == nil {
		s.recent, s.lastSeen, s.notified = map[string][]sched.RunFailure{}, map[string]time.Time{}, map[string]bool{}
	}
	sig := f.Signature
	if prev, ok := s.lastSeen[sig]; ok && f.At.Sub(prev) >= systemicQuiet {
		delete(s.notified, sig) // a new incident of the same signature
	}
	s.lastSeen[sig] = f.At
	var keep []sched.RunFailure
	for _, o := range s.recent[sig] {
		if f.At.Sub(o.At) <= systemicWindow && o.RunID != f.RunID {
			keep = append(keep, o)
		}
	}
	keep = append(keep, f)
	s.recent[sig] = keep
	if len(keep) < systemicRuns || s.notified[sig] {
		return ""
	}
	s.notified[sig] = true
	return systemicText(keep, f.Detail)
}

// systemicText is the owner's message (Chinese, D-141 4): which steps, what
// failed, the real error lines, how often and how fast, and that nothing was
// paused. It is made for a reader who does not know foreman's internals, so
// it has no signature and none of the log's summary lines.
func systemicText(runs []sched.RunFailure, lastErr string) string {
	var steps []string
	seen := map[string]bool{}
	first, last := runs[0].At, runs[0].At
	for _, r := range runs {
		if !seen[r.StepID] {
			seen[r.StepID] = true
			steps = append(steps, r.StepID)
		}
		if r.At.Before(first) {
			first = r.At
		}
		if r.At.After(last) {
			last = r.At
		}
	}
	mins := int((last.Sub(first) + time.Minute - 1) / time.Minute)
	if mins < 1 {
		mins = 1
	}
	var b strings.Builder
	if len(steps) == 1 {
		fmt.Fprintf(&b, "步骤 %s 在 %d 分钟内以同样的方式失败了 %d 次。\n", steps[0], mins, len(runs))
	} else {
		fmt.Fprintf(&b, "%d 个步骤在 %d 分钟内以同样的方式失败了 %d 次：%s。\n", len(steps), mins, len(runs), strings.Join(steps, "、"))
	}
	cmd, lines := state.FailureDetail(lastErr)
	if cmd != "" {
		fmt.Fprintf(&b, "失败的命令：%s\n", cmd)
	}
	for _, l := range lines {
		fmt.Fprintf(&b, "错误：%s\n", cutRunes(l, maxErrLine))
	}
	if len(lines) == 0 {
		fmt.Fprintf(&b, "错误：%s\n", cutRunes(strings.Join(strings.Fields(lastErr), " "), maxExcerpt))
	}
	b.WriteString("foreman 没有因为这条通知暂停任何事情；请检查环境或这个步骤。")
	return b.String()
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// recordTickError is the notice of a step whose Tick failed twice the same way
// and was put on the infra backoff (D-149): one message per step and error
// signature, at once. The step retries by itself once the error is gone. The
// set is in memory, so a restart may repeat the message.
func (s *Systemic) recordTickError(f sched.RunFailure) (text string, handled bool) {
	if reason, ok := strings.CutPrefix(f.Detail, model.NeedsActionPrefix); ok { // D-151
		return s.once(f, reason+"\n处理好之后运行 foreman resume 继续（或 foreman cancel 放弃）；这个错误不会自己消失，所以没有重试。"), true
	}
	msg, ok := strings.CutPrefix(f.Detail, model.TickErrorPrefix)
	if !ok {
		return "", false
	}
	excerpt := strings.Join(strings.Fields(msg), " ")
	if r := []rune(excerpt); len(r) > maxExcerpt {
		excerpt = string(r[:maxExcerpt]) + "…"
	}
	return s.once(f, fmt.Sprintf("步骤 %s 连续两次出错，已暂停并按退避重试：\n%s\n原因解除后会自动继续；若错误是缺少工具，请按提示安装（foremand 不会自己安装）。也可用 foreman resume 处理。", f.StepID, excerpt)), true
}

// once returns text the first time a step and signature are reported, "" after.
func (s *Systemic) once(f sched.RunFailure, text string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tickSeen == nil {
		s.tickSeen = map[string]bool{}
	}
	key := f.StepID + " " + f.Signature
	if s.tickSeen[key] {
		return ""
	}
	s.tickSeen[key] = true
	return text
}
