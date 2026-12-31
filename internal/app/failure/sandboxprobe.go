package failure

// D-719: once a day foremand runs the sandbox probe against its configured srt
// builds and tells the owner when it starts to fail. It only informs: nothing
// waits for it and no requirement is held.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/sandbox/probe"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	sandboxProbeKey   = "sandbox.probe"
	sandboxProbeLimit = 5 * time.Minute // both builds; each check has its own 30s
)

// sandboxRecord is the last run, kept in global.db.
type sandboxRecord struct {
	Day  string    `json:"day"`
	At   time.Time `json:"at"`
	Why  string    `json:"why"`  // empty: it passed
	Told bool      `json:"told"` // the owner knows of this failing streak
}

// SandboxProbe runs the daily probe off the daemon loop, one run at a time.
type SandboxProbe struct {
	on, busy atomic.Bool
	// probe runs the checks against one srt build; nil is the real probe.
	probe func(ctx context.Context, l launch.Launcher, sysv bool) (probe.Report, error)
	root  string // of its scratch directories; empty is /tmp (short, for srt's socket)
}

// Tick starts the day's probe when it is due: once a day from at (HH:MM; empty
// is off).
func (p *SandboxProbe) Tick(ctx context.Context, at, srt, sysv, node string, st *sqlite.Stores, clk clock.Clock, wg *sync.WaitGroup) {
	p.on.Store(at != "")
	if at == "" || !p.busy.CompareAndSwap(false, true) {
		return
	}
	now := clk.Now()
	var last sandboxRecord
	err := st.Global.LoadMeta(ctx, sandboxProbeKey, &last)
	if err != nil || last.Day == now.Format(time.DateOnly) || now.Format("15:04") < at {
		p.busy.Store(false)
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer p.busy.Store(false)
		run, cancel := clock.WithTimeout(ctx, clk, sandboxProbeLimit)
		defer cancel()
		why := p.check(run, clk, launch.Launcher{SrtPath: srt, SrtSysvPath: sysv, NodeDir: node})
		if ctx.Err() != nil {
			return // the daemon is stopping: no verdict
		}
		if run.Err() != nil {
			why = fmt.Sprintf("探测没有在 %s 内完成；%s", sandboxProbeLimit, why)
		}
		rec := sandboxRecord{Day: now.Format(time.DateOnly), At: now, Why: why, Told: why != "" && last.Told}
		if why != "" && !rec.Told {
			rec.Told = tellSandbox(ctx, st.Work, clk, why) == nil
		}
		// An unsaved record only means the probe runs again at the next tick.
		_ = st.Global.SaveMeta(ctx, sandboxProbeKey, rec)
	}()
}

// check is why the sandbox is not as it should be, "" when every check of every
// configured build passed. A probe that cannot run is a failure.
func (p *SandboxProbe) check(ctx context.Context, clk clock.Clock, l launch.Launcher) string {
	if l.SrtPath == "" {
		return "未配置 sandbox.srt_path，探测无法运行"
	}
	l, err := l.Resolve()
	if err != nil {
		return "探测无法运行：" + err.Error()
	}
	run := p.probe
	if run == nil {
		run = func(ctx context.Context, l launch.Launcher, sysv bool) (probe.Report, error) {
			return probeOnce(ctx, clk, p.root, l, sysv)
		}
	}
	builds := map[bool]string{false: "srt"}
	if l.SrtSysvPath != "" {
		builds[true] = "SysV srt"
	}
	var bad []string
	for _, sysv := range []bool{false, true} {
		name, ok := builds[sysv]
		if !ok {
			continue
		}
		r, err := run(ctx, l, sysv)
		switch {
		case err != nil:
			bad = append(bad, name+" 探测无法运行："+err.Error())
		case len(r.Results) == 0:
			bad = append(bad, name+" 探测没有任何结果")
		}
		for _, c := range r.Results {
			if c.Status != probe.Pass {
				bad = append(bad, fmt.Sprintf("%s 的 %s 检查未通过（%s）", name, c.Name, c.Detail))
			}
		}
	}
	return state.Redact(strings.Join(bad, "；"))
}

// probeOnce runs the probe in scratch directories of its own, removed after.
func probeOnce(ctx context.Context, clk clock.Clock, root string, l launch.Launcher, sysv bool) (probe.Report, error) {
	if root == "" {
		root = "/tmp"
	}
	base, err := os.MkdirTemp(root, "fmsp")
	if err != nil {
		return probe.Report{}, err
	}
	defer os.RemoveAll(base)
	if base, err = filepath.EvalSymlinks(base); err != nil {
		return probe.Report{}, err
	}
	denied := filepath.Join(base, "secrets")
	for _, d := range []string{denied, base + "/repo", base + "/run", base + "/home"} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return probe.Report{}, err
		}
	}
	pol, err := policy.New(policy.Inputs{
		SessionRepo: base + "/repo", RunTmp: base + "/run", ForemanHome: base + "/home", DenyRead: []string{denied},
		SessionGit: policy.SessionGit{Name: "probe", Email: "probe@users.noreply.example", DefaultBranch: "main"},
		LocalBind:  true, SysvIPC: sysv, Path: "/usr/bin:/bin:/usr/sbin:/sbin",
	})
	if err != nil {
		return probe.Report{}, err
	}
	return probe.Run(ctx, probe.Config{Launcher: l, Policy: pol, DeniedPath: denied, Clock: clk}), nil
}

// tellSandbox queues the owner's one message of a failing streak.
func tellSandbox(ctx context.Context, work *sqlite.DB, clk clock.Clock, why string) error {
	msg := "沙箱探测未通过：" + why
	const tail = "\n需求照常开工。\n你要做的：在主窗口查看原因（foreman status 的隐私复查段）并修复"
	if room := note.MaxText - len(tail); len(msg) > room {
		msg = strings.ToValidUTF8(msg[:room], "")
	}
	now := clk.Now().UTC().Format("2006-01-02T15:04:05Z")
	return queueNotice(ctx, work, "sandbox-probe@"+now, msg+tail, now)
}

// Lines is the status line of the probe; none while it is off.
func (p *SandboxProbe) Lines(db *sqlite.DB) []string {
	if !p.on.Load() {
		return nil
	}
	var rec sandboxRecord
	if err := db.LoadMeta(context.Background(), sandboxProbeKey, &rec); err != nil {
		return []string{"沙箱探测：记录读取失败"}
	}
	switch {
	case rec.Day == "":
		return []string{"沙箱探测：尚未运行"}
	case rec.Why == "":
		return []string{fmt.Sprintf("沙箱探测：%s 通过", rec.At.Format("2006-01-02 15:04"))}
	}
	return []string{fmt.Sprintf("沙箱探测：%s 失败：%s", rec.At.Format("2006-01-02 15:04"), rec.Why)}
}
