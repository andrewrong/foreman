package rehearse

import (
	"context"
	"fmt"
)

// DryRun runs the L0 commands and the [[ci]] l0 rows in a clean checkout, in
// the tool environment draft check uses (Acc). A failing command fails the
// stage; no command at all fails it too.
func DryRun(ctx context.Context, acc Acc, dir string, cmds []string) Step {
	st := Step{Stage: StageDryRun, Name: "L0 命令在干净检出上运行", Class: ClassProject}
	if len(cmds) == 0 {
		st.Detail = "没有任何 L0 命令可演练"
		return st
	}
	acc = acc.Filled()
	env, prefix, _, err := acc.Tools(dir)
	if err != nil {
		st.Detail, st.Class = err.Error(), ClassForeman
		return st
	}
	for _, c := range cmds {
		out, exit, err := acc.Sh(ctx, dir, env, prefix, c)
		if err != nil || exit != 0 {
			if len(out) > 600 {
				out = out[len(out)-600:]
			}
			st.Detail = fmt.Sprintf("命令失败：%s\n(exit %d, %v)\n%s", c, exit, err, out)
			return st
		}
	}
	st.OK = true
	return st
}
