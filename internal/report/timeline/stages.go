package timeline

import (
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// stage sums the Runs of one role; noCost and noCPU count those without the
// measurement, which is not the same as zero.
type stage struct {
	runs, noCost, noCPU int
	wall, cpu           time.Duration
	cost                float64
}

// renderStages prints, per stage, the number of Runs, their wall time, cost and
// CPU, then the command totals of the check Runs by category (D-641). A check
// Run calls no model, so it has no cost.
func renderStages(b *strings.Builder, t Timeline) {
	if len(t.Runs) == 0 {
		return
	}
	var roles []string
	stages := map[string]*stage{}
	cmds := map[string]model.CmdTotal{}
	for _, r := range t.Runs {
		s := stages[r.Role]
		if s == nil {
			s = &stage{}
			stages[r.Role], roles = s, append(roles, r.Role)
		}
		s.runs++
		end := r.End
		if end.IsZero() {
			end = t.End
		}
		s.wall += end.Sub(r.Start)
		if r.Costed {
			s.cost += r.Cost
		} else {
			s.noCost++
		}
		cpu := r.Rec.CPUMS
		for _, c := range r.Rec.Totals {
			cpu += c.CPUMS
			key := category(c)
			sum := cmds[key]
			sum.Count, sum.WallMS, sum.CPUMS = sum.Count+c.Count, sum.WallMS+c.WallMS, sum.CPUMS+c.CPUMS
			cmds[key] = sum
		}
		if cpu == 0 {
			s.noCPU++
		}
		s.cpu += ms(cpu)
	}
	b.WriteString("\n分阶段\n阶段          次数  墙钟      费用       CPU\n")
	for _, role := range roles {
		s := stages[role]
		cost := "-"
		if role != "check" {
			cost = partly(fmt.Sprintf("$%.2f", s.cost), s.noCost, s.runs)
		}
		fmt.Fprintf(b, "%s  %d  %-8s  %s  %s\n", pad(roleKind(role), 12), s.runs, dur(s.wall), pad(cost, 9), partly(dur(s.cpu), s.noCPU, s.runs))
	}
	if len(cmds) > 0 {
		b.WriteString("\n检查命令合计（全部命令；墙钟 / CPU）\n")
		for _, key := range []string{"测试 L0", "测试 验收", "测试 红绿重放", "静态检查", "安装依赖", "其他"} {
			if c, ok := cmds[key]; ok {
				fmt.Fprintf(b, "%s%2d 条  %s / %s\n", pad(key, 15), c.Count, dur(ms(c.WallMS)), cpuText(c.CPUMS))
			}
		}
	}
	b.WriteString("说明：CPU 只计被回收的子进程，脱离或被强杀的进程和基线重跑漏记，数字可能偏低。\n")
}

// category names a command total: tests are split by phase, the rest is not.
func category(c model.CmdTotal) string {
	switch c.Kind {
	case model.KindTest:
		return "测试 " + label(map[string]string{model.PhaseL0: "L0", model.PhaseAcceptance: "验收", model.PhaseReplay: "红绿重放"}, c.Phase)
	case model.KindLint:
		return "静态检查"
	case model.KindInstall:
		return "安装依赖"
	}
	return "其他"
}

// partly says how many of the Runs behind a sum were not measured.
func partly(sum string, missing, runs int) string {
	switch missing {
	case 0:
		return sum
	case runs:
		return unrecorded
	}
	return fmt.Sprintf("%s（%d 次未记录）", sum, missing)
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// cpuText is a CPU time, where 0 means it was not measured.
func cpuText(n int64) string {
	if n == 0 {
		return unrecorded
	}
	return dur(ms(n))
}
