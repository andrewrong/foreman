package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/app/stages"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// `foreman l0 try` (D-324): one candidate L0 command run in the project's real
// check sandbox on the default-branch head, so the owner sees every failure
// before putting the command into the project's config. It only reads.

// tryRunID is the Run id of a try run; its run directory (lang "try") is apart
// from the health check's, so a try never disturbs the project's warm caches.
const tryRunID = "try"

// newTryRunner builds Project.try: sync the integration directory, take the
// default branch head and run argv through the health runner. Nothing of the
// result is recorded and the breaker is not told: the run's OnEnv is unset.
func newTryRunner(home, project string, p *Project, c stages.Check) func(context.Context, []string) (stagecheck.Health, error) {
	return func(ctx context.Context, argv []string) (stagecheck.Health, error) {
		if err := p.Integ.SyncFromMirror(ctx); err != nil {
			return stagecheck.Health{}, fmt.Errorf("sync integration dir: %w", err)
		}
		def, err := p.Mirror.TargetBranch(ctx)
		if err != nil {
			return stagecheck.Health{}, err
		}
		sha, err := p.Mirror.BranchSHA(ctx, def)
		if err != nil {
			return stagecheck.Health{}, err
		}
		dir, err := stagecheck.HealthRunDir(home, project, tryRunID)
		if err != nil {
			return stagecheck.Health{}, err
		}
		return stagecheck.RunHealth(ctx, c.Env(), stagecheck.HealthRequest{RunID: tryRunID, Head: sha, RunDir: dir, Commands: [][]string{argv}})
	}
}

// L0Try is server.Source.L0Try: it runs argv on project and returns the report.
func (a *App) L0Try(ctx context.Context, project string, argv []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("没有给出要试跑的命令")
	}
	for _, p := range a.Projects {
		if p.ProjectID != project {
			continue
		}
		if p.try == nil {
			return "", fmt.Errorf("项目 %q 不能试跑", project)
		}
		h, err := p.try(ctx, argv)
		if err != nil {
			return "", fmt.Errorf("试跑未能进行：%w", err)
		}
		return formatTry(project, argv, h), nil
	}
	return "", fmt.Errorf("项目 %q 不存在或不是被服务的项目", project)
}

// formatTry is the report of one try run. The health check does not keep the
// command's own exit status, so the code is 0 for a pass and 1 for any failure.
func formatTry(project string, argv []string, h stagecheck.Health) string {
	var b strings.Builder
	code := 1
	if h.OK {
		code = 0
	}
	fmt.Fprintf(&b, "试跑 %s @ %s：%s\n退出码：%d（%s）\n", project, short12(h.Head), strings.Join(argv, " "), code, map[bool]string{true: "通过", false: "失败"}[h.OK])
	if h.OK {
		return b.String()
	}
	if h.Detail != "" {
		// A timeout is an infra result (D-195), not an environment class.
		label := "原因"
		if strings.Contains(h.Detail, "timed out") {
			label = "超时"
		}
		fmt.Fprintf(&b, "%s：%s\n", label, h.Detail)
	}
	if h.Env && h.EnvSig != "" {
		fmt.Fprintf(&b, "环境类失败（%s）：命令没能在沙箱里正常运行，不是项目自己的测试失败\n", h.EnvSig)
	}
	if len(h.Failing) > 0 {
		tests := 0
		for _, f := range h.Failing {
			tests += len(f.Tests)
		}
		fmt.Fprintf(&b, "失败的包与测试（%d 个包，%d 个测试）：\n", len(h.Failing), tests)
		for _, f := range h.Failing {
			fmt.Fprintf(&b, "  %s：%s\n", f.Pkg, strings.Join(f.Tests, " "))
		}
	} else if h.LogTail != "" {
		fmt.Fprintf(&b, "没有解析出失败的包与测试，日志末尾（已脱敏）：\n%s\n", strings.TrimRight(h.LogTail, "\n"))
	}
	if hy := stagecheck.ClassifyHygiene(h.LogTail, false); len(hy.Items) > 0 {
		b.WriteString("测试卫生分类（接入标准 S2）：\n")
		for _, it := range hy.Items {
			fmt.Fprintf(&b, "  [%s] %s %s：%s\n", it.Class, it.Pkg, it.Test, it.Hint)
		}
	}
	return b.String()
}
