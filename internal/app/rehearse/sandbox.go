package rehearse

import (
	"context"
	"strings"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// SandboxDryRun is stage 2 judged on a run of the project's L0 in the same
// sandbox, with the same access settings, as the pre-dispatch self-check and
// the coder's L0 (D-464): a bind, write or network refusal that only the
// sandbox makes shows up here, not after onboarding. run does the run; this
// only turns its verdict into a step. An L0 that fails because the sandbox
// refused something names the access setting that probably lifts it.
func SandboxDryRun(ctx context.Context, run func(ctx context.Context) (stagecheck.Health, error)) Step {
	st := Step{Stage: StageDryRun, Name: "L0 命令在项目沙箱内运行", Class: ClassProject}
	h, err := run(ctx)
	if err != nil {
		st.Detail, st.Class = "L0 未能在沙箱内运行："+err.Error(), ClassForeman
		return st
	}
	if h.OK {
		st.OK = true
		return st
	}
	var b strings.Builder
	b.WriteString("沙箱内 L0 失败")
	if len(h.Command) > 0 {
		b.WriteString("：" + strings.Join(h.Command, " "))
	}
	if h.Detail != "" {
		b.WriteString("\n" + h.Detail)
	}
	if h.LogTail != "" {
		b.WriteString("\n" + strings.TrimRight(h.LogTail, "\n"))
	}
	if h.Env {
		if hint := accessHint(h.Detail + "\n" + h.LogTail); hint != "" {
			b.WriteString("\n" + hint)
		}
	}
	st.Detail = b.String()
	return st
}

// accessHint names the [access] setting of the project's toml that probably
// lifts the sandbox refusal the log shows, or "".
func accessHint(log string) string {
	low := strings.ToLower(log)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("bind: operation not permitted", "bind: permission denied"):
		return "这是沙箱拒绝监听本机端口，多半是项目配置缺 access.local_bind = true（D-103）；补上后重跑演练。"
	case has("could not create shared memory segment", "failed system call was shmget", "could not create semaphores", "failed system call was semget"):
		return "这是沙箱拒绝 SysV 共享内存或信号量，多半是项目配置缺 access.sysv_ipc = true（D-313）；补上后重跑演练。"
	case has("blocked by network allowlist"):
		return "这是沙箱网络白名单拒绝了某个主机，多半需要把它加进项目配置的 access.r1_declared（D-365）；补上后重跑演练。"
	}
	return ""
}
