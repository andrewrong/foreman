package history

import (
	"fmt"
	"strconv"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// Marks of the tmp root's free space (D-569): new sessions are held below
// tmpLowFree and resume at tmpResumeFree, so a reading that hovers around one
// mark does not flap.
const (
	tmpLowFree      = 15
	tmpResumeFree   = 20
	gocacheEvery    = 10 * time.Minute
	tmpLowKey       = "tmp-low"
	tmpGocacheKey   = "tmp-gocache"
	tmpGocacheLabel = "gocache"
)

// TmpGauge reads the tmp root (shorttmp.Gauge).
type TmpGauge interface {
	FreePercent() (int, bool)
	CacheBytes() int64
	VolumeFree() (int, bool)
}

// TmpLow reports whether the tmp root is short of space, which holds new
// sessions. A nil Watcher or one without a gauge never holds.
func (w *Watcher) TmpLow() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tmpLow
}

// tmpConds reads the tmp root and returns its alert conditions: space below the
// low mark, and a shared Go build cache above its limit. The scheduler's sweep trims it (D-606); nothing here cleans.
func (w *Watcher) tmpConds(now time.Time) []cond {
	if w.Tmp == nil {
		return nil
	}
	var out []cond
	if free, ok := w.Tmp.FreePercent(); ok {
		switch {
		case free < tmpLowFree && !w.tmpLow:
			w.tmpLow = true
			w.tmpOcc++
		case free >= tmpResumeFree:
			w.tmpLow = false
		}
		if w.tmpLow {
			out = append(out, cond{key: tmpLowKey, occurrence: strconv.Itoa(w.tmpOcc),
				text: fmt.Sprintf("临时目录空间不足：仅剩 %d%% 可用，已暂停派发新会话，回升到 %d%% 后自动恢复", free, tmpResumeFree)})
		}
	}
	if w.cacheAt.IsZero() || now.Sub(w.cacheAt) >= gocacheEvery {
		w.cacheAt, w.cacheBytes = now, w.Tmp.CacheBytes()
	}
	free, ok := w.Tmp.VolumeFree()
	if limit := shorttmp.CacheCap(0, free, ok); w.cacheBytes > limit {
		out = append(out, cond{key: tmpGocacheKey, occurrence: "over",
			text: fmt.Sprintf("临时目录里的 %s 已达 %.1f GiB（上限 %d GiB），foreman 每 10 分钟自动清理最久未用的条目；若有构建进程正占用缓存（持有使用锁），会推迟到它们结束后自动重试，无需人工介入", tmpGocacheLabel, float64(w.cacheBytes)/(1<<30), limit>>30)})
	}
	return out
}
