package history

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/procid"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// Thresholds of the abnormal-usage alerts (D-120 3) and the dedupe period of
// the repeatable alerts.
const (
	RepeatEvery      = 6 * time.Hour
	baselineSpan     = 7 * 24 * time.Hour
	ghFactor         = 5
	ghMinCalls       = 300
	costFactor       = 3
	costMinMicroUSD  = 5_000_000
	minBaselineHours = 6 // less history than this says nothing about "normal"
	checkEvery       = time.Minute
)

// Watcher turns readings and history into owner alerts (resources.yaml
// alerts, D-120 3) and the resource lines of `foreman status`. Safe for
// concurrent use.
type Watcher struct {
	Hist   *History
	Meters *meter.Store
	Config meter.Config
	Clock  clock.Clock
	// Send delivers an owner notice (Telegram); nil keeps alerts in status only.
	Send func(ctx context.Context, text string) error
	// Quiet reports whether the owner's quiet window is active; warn and
	// abnormal-usage notices wait for its end, floor and exhaustion do not.
	Quiet func(time.Time) bool
	// Loc decides "today" for the daily model cost; nil means time.Local.
	Loc *time.Location
	// Tmp reads the tmp root; nil turns the space and cache alerts off (D-569).
	Tmp TmpGauge
	// Stale lists the processes of a program that run a replaced or deleted
	// file (procid.StaleExecutables); nil turns that notice off (D-574).
	Stale func(name string) ([]procid.Stale, error)
	// StaleFile keeps what was already told across restarts; empty keeps it in memory.
	StaleFile string

	mu        sync.Mutex
	sent      map[string]time.Time // repeatable alert key -> last send
	occurred  map[string]string    // once-per-occurrence key -> occurrence id
	active    []string
	lastCheck time.Time
	abn       []abnormal

	seen       string // the stale-exe occurrences last written to StaleFile
	tmpLow     bool
	tmpOcc     int
	cacheAt    time.Time
	cacheBytes int64
}

type abnormal struct {
	kind, line string
}

func (w *Watcher) loc() *time.Location {
	if w.Loc == nil {
		return time.Local
	}
	return w.Loc
}

// Tick evaluates every alert condition and sends what is due. Resource
// levels are read on every call; the history queries run at most once a
// minute.
func (w *Watcher) Tick(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sent == nil {
		w.sent, w.occurred = map[string]time.Time{}, map[string]string{}
		w.loadStale()
	}
	now := w.Clock.Now()
	var errs []error
	var active []string
	for _, c := range w.levels(now) {
		active = append(active, c.text)
		if err := w.emit(ctx, now, c); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, w.saveStale())
	if w.lastCheck.IsZero() || now.Sub(w.lastCheck) >= checkEvery {
		abn, err := w.abnormal(ctx, now)
		if err != nil {
			errs = append(errs, err)
		} else {
			w.abn, w.lastCheck = abn, now
		}
	}
	for _, a := range w.abn {
		active = append(active, a.line)
		if err := w.emit(ctx, now, cond{key: "abnormal:" + a.kind, text: a.line, repeat: true}); err != nil {
			errs = append(errs, err)
		}
	}
	w.active = active
	return errors.Join(errs...)
}

// Alerts returns the conditions that held at the last Tick, one Chinese line
// each, for `foreman status`.
func (w *Watcher) Alerts() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.active...)
}

// cond is one alert condition. urgent ones bypass the quiet window; repeat
// ones are sent at most once per RepeatEvery per key, the others once per
// occurrence id.
type cond struct {
	key, occurrence, text string
	urgent, repeat        bool
}

func (w *Watcher) emit(ctx context.Context, now time.Time, c cond) error {
	if c.repeat {
		if t, ok := w.sent[c.key]; ok && now.Sub(t) < RepeatEvery {
			return nil
		}
	} else if prev, ok := w.occurred[c.key]; ok && prev == c.occurrence {
		return nil
	}
	if w.Send == nil || (!c.urgent && w.Quiet != nil && w.Quiet(now)) {
		return nil // not marked: sent after the window if the condition still holds
	}
	if err := w.Send(ctx, c.text); err != nil {
		return fmt.Errorf("resource alert %s: %w", c.key, err)
	}
	w.sent[c.key], w.occurred[c.key] = now, c.occurrence
	return nil
}

func watched(res string) bool {
	return strings.HasPrefix(res, "model/") || res == ResGitHubREST || res == ResGitHubGraphQL
}

// levels lists the resources below warn, below floor or exhausted. A floor or
// exhaustion that no longer holds forgets its occurrence, so the next one
// alerts again.
func (w *Watcher) levels(now time.Time) []cond {
	var out []cond
	holds := map[string]bool{}
	exhausted := w.Meters.Exhausted(now)
	for res, until := range exhausted {
		if !watched(res) {
			continue
		}
		key := "exhausted:" + res
		holds[key] = true
		out = append(out, cond{key: key, occurrence: until.UTC().Format(time.RFC3339), urgent: true,
			text: fmt.Sprintf("资源耗尽：%s 已被标记耗尽，%s 前不再派发", res, until.In(w.loc()).Format("01-02 15:04"))})
	}
	for _, p := range []string{"model/", ResGitHubREST, ResGitHubGraphQL} {
		for _, r := range w.Meters.WithPrefix(p) {
			if _, done := exhausted[r.Resource]; done || !watched(r.Resource) || r.Capacity <= 0 {
				continue
			}
			if !r.ResetsAt.IsZero() && !now.Before(r.ResetsAt) {
				continue // the window has reset since this reading
			}
			k, ok := w.Config.Resolve(r.Resource)
			if !ok {
				continue
			}
			left := r.Remaining()
			switch {
			case !k.Floor.None() && left < k.Floor.Of(r.Capacity):
				key := "floor:" + r.Resource
				holds[key] = true
				out = append(out, cond{key: key, urgent: true, text: "资源低于下限：" + w.describe(r, "，已暂停派发")})
			case !k.Warn.None() && left < k.Warn.Of(r.Capacity):
				out = append(out, cond{key: "warn:" + r.Resource, repeat: true, text: "资源不足：" + w.describe(r, "")})
			}
		}
	}
	for _, c := range w.tmpConds(now) {
		holds[c.key] = true
		out = append(out, c)
	}
	w.staleConds(holds, &out)
	for key := range w.occurred {
		if (strings.HasPrefix(key, "floor:") || strings.HasPrefix(key, staleKey) || strings.HasPrefix(key, "exhausted:") || key == tmpGocacheKey || key == tmpLowKey) && !holds[key] {
			delete(w.occurred, key)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

func (w *Watcher) describe(r meter.Reading, tail string) string {
	s := fmt.Sprintf("%s 剩余 %d/%d", r.Resource, r.Remaining(), r.Capacity)
	if !r.ResetsAt.IsZero() {
		s += "，重置于 " + r.ResetsAt.In(w.loc()).Format("01-02 15:04")
	}
	return s + tail
}

// abnormal computes the abnormal-usage conditions, one per kind, naming every
// project that exceeds its own baseline.
func (w *Watcher) abnormal(ctx context.Context, now time.Time) ([]abnormal, error) {
	var out []abnormal
	hour := func(t time.Time) time.Time { return t.Truncate(time.Hour) }
	nextHour := func(t time.Time) time.Time { return t.Add(time.Hour) }
	curH := hour(now)
	fromH := curH.Add(-baselineSpan)
	gh, err := w.Hist.load(ctx, ResGitHubREST, fromH, curH.Add(time.Hour), hour)
	if err != nil {
		return nil, err
	}
	var hot []string
	for _, p := range sortedKeys(gh) {
		med, n := baseline(gh[p], fromH, curH, nextHour)
		calls := lastHourOf(gh[p], now)
		if n >= minBaselineHours && calls >= ghMinCalls && float64(calls) > ghFactor*med {
			hot = append(hot, fmt.Sprintf("%s 最近一小时 %d 次（7 天小时中位数 %.0f）", projectName(p), calls, med))
		}
	}
	if len(hot) > 0 {
		out = append(out, abnormal{"github-rest", "GitHub REST 调用量异常：" + strings.Join(hot, "；")})
	}

	loc := w.loc()
	day := func(t time.Time) time.Time {
		l := t.In(loc)
		return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
	}
	nextDay := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	today := day(now)
	fromD := today.AddDate(0, 0, -7)
	cost, err := w.Hist.load(ctx, ResModelCost, fromD, now.Add(time.Hour), day)
	if err != nil {
		return nil, err
	}
	hot = nil
	for _, p := range sortedKeys(cost) {
		med, n := baseline(cost[p], fromD, today, nextDay)
		spent := float64(cost[p][today.Unix()])
		if n >= 1 && spent >= costMinMicroUSD && spent > costFactor*med {
			hot = append(hot, fmt.Sprintf("%s 今日 $%.2f（7 天日中位数 $%.2f）", projectName(p), spent/1e6, med/1e6))
		}
	}
	if len(hot) > 0 {
		out = append(out, abnormal{"model-cost", "模型费用异常：" + strings.Join(hot, "；")})
	}
	return out, nil
}

func projectName(p string) string {
	if p == "" {
		return "（全局）"
	}
	return p
}

func sortedKeys(s series) []string {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
