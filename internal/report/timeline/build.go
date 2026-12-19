// Package timeline answers "where did the wall time of a requirement go"
// (D-186): it lays the records of foremand.jsonl and the runs table of one
// requirement on one time axis, one segment after the other, so that the
// segments add up to the total. It only reads.
package timeline

import (
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Rec is one log record of the requirement (see ReadLog).
type Rec struct {
	At                                 time.Time
	Event, Step, State, Reason, Detail string
	Kind, Cause, Hold, Trigger         string // wait_cause, hold_change
	Opened, Created, Started, Ended    time.Time
}

// Run is one row of the runs table; End is zero while the Run is open.
type Run struct {
	ID, Step, Role string
	// Cmds are the slowest L0 and acceptance commands of a check Run (D-541 3),
	// slowest first; nil for a Run recorded before they were kept.
	Cmds       []model.CmdTime
	Start, End time.Time
	// Running is when the Run went from pending to running; zero for a Run
	// recorded before D-541 (the split is then unknown, not guessed).
	Running time.Time
}

// Hold is a stretch the requirement waited on an ask; End is zero while the ask
// is open.
type Hold struct {
	Start, End time.Time
	Reason     string
}

// Input is everything Build needs.
type Input struct {
	Req    string
	Now    time.Time
	Recs   []Rec
	Runs   []Run
	Merged bool
	Holds  []Hold
}

// Seg is one stretch of time with one kind and one reason.
type Seg struct {
	Start, End   time.Time
	Kind, Reason string
}

// Timeline is the result. A zero Accepted, FirstRun, PROpened means the
// record is missing (an old requirement).
type Timeline struct {
	Req                          string
	Start, End                   time.Time
	Segs                         []Seg
	Accepted, FirstRun, PROpened time.Time
	InProgress, Merged           bool
	// Checks are the check Runs in start order, with their command times.
	Checks []Run
}

// Total is the wall time the segments add up to.
func (t Timeline) Total() time.Duration { return t.End.Sub(t.Start) }

const (
	KindGap  = "间隙"
	KindPR   = "推送与建 PR"
	KindCIQ  = "CI 排队"
	KindCIR  = "CI 运行"
	KindCI   = "CI 其他"
	KindHold = "挂起"
	// KindCheckQ is a check Run waiting for a slot (pending), D-541.
	KindCheckQ = "检查排队"
	KindWait   = "等待"
	KindQ      = "排队"
	KindStop   = "暂停"
)

// label maps a code to its Chinese text; an unknown code shows as itself.
func label(table map[string]string, code string) string {
	if v := table[code]; v != "" {
		return v
	}
	return code
}

func roleKind(role string) string {
	return label(map[string]string{"coder": "编码", "reviewer": "评审", "check": "检查", "planner": "规划", "intake": "接收分析",
		"rescuer": "救援", "diagnoser": "诊断", "improver": "改进", "merge": "合并"}, role)
}

func waitReason(r string) string {
	return label(map[string]string{"deps": "等待依赖步骤", "quota": "等待额度", "access": "等待授权", "rescue": "等待救援决定",
		"hold": "等待挂起处理", "fix": "等待修复步骤"}, r)
}

func queueReason(r string) string {
	return label(map[string]string{"not-served": "需求未被调度器放行", "halt": "排空或熔断，暂停派发", "health-gate": "健康门未放行", "quota-scarce": "额度紧张，只派 P0/P1"}, r)
}

func pauseReason(r string) string {
	return label(map[string]string{"quota": "额度用尽，等待重置", "halt": "排空或熔断，Run 退回等待", "quota-scarce": "额度紧张，只派 P0/P1，Run 退回等待"}, r)
}

type stepSt struct{ state, reason, detail, queue, pause string }

type machine struct {
	steps  map[string]*stepSt
	hold   string
	trig   string
	recs   []Rec
	next   int
	runs   []Run
	opened time.Time
	ci     []Rec
	holds  []Hold
}

func (m *machine) advance(to time.Time) {
	for m.next < len(m.recs) && !m.recs[m.next].At.After(to) {
		r := m.recs[m.next]
		m.next++
		switch {
		case r.Event == "hold_change":
			m.hold, m.trig = r.Hold, r.Trigger
			if m.hold == "none" {
				m.hold = ""
			}
		case r.Event == "wait_cause" && r.Step != "":
			s := m.step(r.Step)
			if r.Kind == "queue" {
				s.queue = r.Cause
			} else {
				s.pause = r.Cause
			}
		case r.State != "" && r.Step != "":
			m.steps[r.Step] = &stepSt{state: r.State, reason: r.Reason, detail: r.Detail}
		}
	}
}

func (m *machine) step(id string) *stepSt {
	if m.steps[id] == nil {
		m.steps[id] = &stepSt{}
	}
	return m.steps[id]
}

func (m *machine) activeRuns(t time.Time) (open []Run) {
	for _, r := range m.runs {
		if !r.Start.After(t) && (r.End.IsZero() || t.Before(r.End)) {
			open = append(open, r)
		}
	}
	return open
}

// at says what the requirement spent the slice starting at t on.
func (m *machine) at(t time.Time) (kind, reason string) {
	runs := m.activeRuns(t)
	ids := make([]string, 0, len(m.steps))
	for id := range m.steps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, r := range runs { // a Run put back to pending by a pause is not working
		if s := m.steps[r.Step]; s != nil && s.pause != "" {
			return KindStop, pauseReason(s.pause) + "（" + short(r.Step) + "）"
		}
	}
	for _, r := range runs {
		if k, why := checkSplit(r, t); k != "" {
			return k, why
		}
		if r.Role != "ci_watch" {
			return roleKind(r.Role), short(r.Step)
		}
	}
	if len(runs) > 0 {
		return m.ci2(t, "")
	}
	for _, h := range m.holds {
		if !t.Before(h.Start) && (h.End.IsZero() || t.Before(h.End)) {
			return KindHold, h.Reason
		}
	}
	if m.hold != "" {
		return KindHold, "hold=" + m.hold + "，触发：" + m.trig
	}
	var wait, queued string
	for _, id := range ids {
		s := m.steps[id]
		switch {
		case s.state == "waiting" && (wait == "" || m.steps[wait].reason != "ci"):
			wait = id
		case s.state == "queued" && queued == "":
			queued = id
		}
	}
	if wait != "" {
		s := m.steps[wait]
		switch s.reason {
		case "ci":
			return m.ci2(t, short(wait))
		case "infra":
			return KindWait, "基础设施故障（" + short(wait) + "）：" + cut(s.detail, 60)
		}
		return KindWait, waitReason(s.reason) + "（" + short(wait) + "）"
	}
	if queued != "" {
		s := m.steps[queued]
		why := "等待调度"
		if s.queue != "" {
			why = queueReason(s.queue)
		}
		return KindQ, why + "（" + short(queued) + "）"
	}
	return KindGap, "没有记录到这段时间的去向（无 Run、无询问、无等待记录）"
}

// checkSplit tells a check Run's wait for a slot from its run (D-541); empty
// when r is not a check or already runs.
func checkSplit(r Run, t time.Time) (kind, reason string) {
	switch {
	case r.Role != "check":
	case !r.Running.IsZero() && t.Before(r.Running):
		return KindCheckQ, "等待检查槽位（" + short(r.Step) + "）"
	case r.Running.IsZero():
		return roleKind(r.Role), short(r.Step) + "（排队与运行未拆分：旧记录没有存开始运行的时刻）"
	}
	return "", ""
}

// ci2 splits a CI wait with the PR time and the workflow-run times.
func (m *machine) ci2(t time.Time, step string) (string, string) {
	if !m.opened.IsZero() && t.Before(m.opened) {
		return KindPR, "推送需求分支并建 PR"
	}
	for _, c := range m.ci {
		switch {
		case !t.Before(c.Created) && t.Before(c.Started):
			return KindCIQ, "GitHub 工作流排队，等待 runner"
		case !t.Before(c.Started) && t.Before(c.Ended):
			return KindCIR, "GitHub 工作流运行"
		}
	}
	if m.opened.IsZero() && len(m.ci) == 0 {
		return "CI 等待", "未记录（排队与运行没有拆分）"
	}
	return KindCI, "轮询间隔、等待 GitHub 看到新提交或读取结论"
}

func short(step string) string {
	for i := len(step) - 1; i >= 0; i-- {
		if step[i] == '/' {
			return step[i+1:]
		}
	}
	return step
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func sec(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// prepRuns cuts the Run times to whole seconds and returns the Runs that have
// started, the first start and the last end.
func prepRuns(in []Run) (runs []Run, first, lastEnd time.Time) {
	for _, r := range in {
		if r.Start.IsZero() {
			continue
		}
		r.Start, r.Running = sec(r.Start), sec(r.Running)
		if !r.End.IsZero() {
			r.End = sec(r.End)
			if r.End.After(lastEnd) {
				lastEnd = r.End
			}
		}
		runs = append(runs, r)
		if first.IsZero() || r.Start.Before(first) {
			first = r.Start
		}
	}
	return runs, first, lastEnd
}

// scanRecs picks the acceptance, the PR time and the CI times out of the
// records and returns the time of the first and the last record.
func scanRecs(recs []Rec, m *machine, tl *Timeline) (first, last time.Time) {
	for _, r := range recs {
		if first.IsZero() {
			first = r.At
		}
		last = r.At
		switch r.Event {
		case "req_accepted":
			if tl.Accepted.IsZero() {
				tl.Accepted = r.At
			}
		case "pr_opened":
			if tl.PROpened.IsZero() {
				tl.PROpened = r.Opened
				m.opened = r.Opened
			}
		case "ci_timing":
			m.ci = append(m.ci, r)
		}
	}
	return first, last
}

// bounds are the instants inside (start, end) at which something changes.
func bounds(tl Timeline, recs []Rec, runs []Run, holds []Hold) []time.Time {
	set := map[time.Time]bool{tl.Start: true, tl.End: true}
	add := func(t time.Time) {
		if !t.IsZero() && t.After(tl.Start) && t.Before(tl.End) {
			set[t] = true
		}
	}
	for _, r := range recs {
		for _, t := range []time.Time{r.At, r.Opened, r.Created, r.Started, r.Ended} {
			add(t)
		}
	}
	for _, r := range runs {
		add(r.Start)
		add(r.End)
		add(r.Running)
	}
	for _, h := range holds {
		add(h.Start)
		add(h.End)
	}
	bs := make([]time.Time, 0, len(set))
	for b := range set {
		bs = append(bs, b)
	}
	sort.Slice(bs, func(i, j int) bool { return bs[i].Before(bs[j]) })
	return bs
}

// Build lays the records on the axis. Times are cut to whole seconds, so the
// segments add up to the total exactly.
func Build(in Input) Timeline {
	tl := Timeline{Req: in.Req, Merged: in.Merged}
	recs := append([]Rec(nil), in.Recs...)
	for i := range recs {
		r := &recs[i]
		r.At = sec(r.At)
		r.Opened, r.Created, r.Started, r.Ended = sec(r.Opened), sec(r.Created), sec(r.Started), sec(r.Ended)
	}
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].At.Before(recs[j].At) })
	runs, firstRun, lastEnd := prepRuns(in.Runs)
	tl.FirstRun = firstRun
	for _, r := range runs {
		if r.Role == "check" {
			tl.Checks = append(tl.Checks, r)
		}
	}
	var holds []Hold
	for _, h := range in.Holds {
		h.Start, h.End = sec(h.Start), sec(h.End)
		holds = append(holds, h)
	}
	m := &machine{holds: holds, steps: map[string]*stepSt{}, recs: recs, runs: runs}
	first, lastRec := scanRecs(recs, m, &tl)
	tl.Start = tl.Accepted
	if tl.Start.IsZero() { // an old requirement: the first thing recorded
		for _, c := range []time.Time{first, tl.FirstRun} {
			if !c.IsZero() && (tl.Start.IsZero() || c.Before(tl.Start)) {
				tl.Start = c
			}
		}
	}
	tl.End = sec(in.Now)
	if in.Merged {
		tl.End = lastEnd
		if lastRec.After(tl.End) {
			tl.End = lastRec
		}
	} else {
		tl.InProgress = true
	}
	if tl.Start.IsZero() || !tl.End.After(tl.Start) {
		tl.End = tl.Start
		return tl
	}
	bs := bounds(tl, recs, runs, holds)
	for i := 0; i+1 < len(bs); i++ {
		m.advance(bs[i])
		kind, reason := m.at(bs[i])
		if n := len(tl.Segs); n > 0 && tl.Segs[n-1].Kind == kind && tl.Segs[n-1].Reason == reason {
			tl.Segs[n-1].End = bs[i+1]
			continue
		}
		tl.Segs = append(tl.Segs, Seg{Start: bs[i], End: bs[i+1], Kind: kind, Reason: reason})
	}
	return tl
}
