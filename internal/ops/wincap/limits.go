package wincap

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// maxBusy is how many calls run at once, over all projects (D-711).
const maxBusy = 2

// admit takes a place among the running calls and counts the call against the
// sliding hour and day of its project; release frees the place. A refusal is
// recorded in rec.
func (b *Broker) admit(project, capability string, p Policy, rec *Record) (release func(), err error) {
	now := b.Clock.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.busy >= maxBusy {
		rec.Outcome = OutcomeBusy
		return nil, fmt.Errorf("同时最多 %d 个 %s 调用在运行，等它们结束再试", maxBusy, capability)
	}
	if err := b.load(); err != nil {
		rec.Outcome = OutcomeError
		return nil, fmt.Errorf("调用次数记录读不出来，没有发送（owner 动作：检查 %s）：%w", filepath.Base(b.Usage), err)
	}
	key := project + "/" + capability
	var day []time.Time
	hour := 0
	for _, t := range b.calls[key] {
		if age := now.Sub(t); age < 24*time.Hour {
			day = append(day, t)
			if age < time.Hour {
				hour++
			}
		}
	}
	b.calls[key] = day
	switch {
	case hour >= p.PerHour:
		rec.Outcome = OutcomeRateLimited
		return nil, fmt.Errorf("项目 %s 每小时最多调用 %d 次（%s_per_hour），稍后再试", project, p.PerHour, capability)
	case p.PerDay > 0 && len(day) >= p.PerDay:
		rec.Outcome = OutcomeDailyLimited
		return nil, fmt.Errorf("项目 %s 每天最多调用 %d 次 %s，已用完，明天再试", project, p.PerDay, capability)
	}
	b.calls[key] = append(day, now)
	if err := b.save(); err != nil {
		b.calls[key] = day
		rec.Outcome = OutcomeError
		return nil, fmt.Errorf("调用次数记录写不进去，没有发送：%w", err)
	}
	b.busy++
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.busy--
	}, nil
}

// load reads the counts once; a file that is not there is no calls yet.
func (b *Broker) load() error {
	if b.calls != nil {
		return nil
	}
	calls := map[string][]time.Time{}
	if b.Usage != "" {
		raw, err := os.ReadFile(b.Usage)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		default:
			if err := json.Unmarshal(raw, &calls); err != nil {
				return err
			}
			if calls == nil { // "null" is no record either
				return errors.New("the call counts file holds no record")
			}
		}
	}
	b.calls = calls
	return nil
}

func (b *Broker) save() error {
	if b.Usage == "" {
		return nil
	}
	raw, err := json.Marshal(b.calls)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.Usage), 0o700); err != nil {
		return err
	}
	tmp := b.Usage + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, b.Usage)
}
