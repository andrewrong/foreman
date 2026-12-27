package draft

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// accHint is the Chinese hint shown with a failure on the base branch.
const accHint = "提示：验收命令在基线分支上失败是正常的（需求的改动还没做）。但如果失败与所提需求无关（例如干净检出上的编译错误、缺文件），说明验收命令缺少准备步骤（例如生成文件、跑脚本）；请把准备步骤写进命令，例如 `bash scripts/xxx.sh && go test ./...`。foreman 自行安装依赖，不要把 pnpm/npm/yarn install 写进命令（检查阶段的 node_modules 是只读共享树，安装会失败）。"

// checkAcceptance runs the draft's command items on a clean checkout of the
// project's base branch and writes what it found to w (D-420). A failure on the
// base branch is shown, not an error: the change is not made yet. It returns
// false only when the tool environment could not be built (nothing ran).
func checkAcceptance(a rehearse.Acc, ctx context.Context, w io.Writer, file string, d model.Draft, p schema.Project, sources []string) bool {
	items := commandItems(d)
	if len(items) == 0 {
		return true
	}
	unrunnable := func(why string) bool {
		fmt.Fprintf(w, "%s: acceptance: could not run: %s\n  hint: 检查环境无法建立，验收命令没有运行；修好上述问题后重新运行 foreman draft check\n", file, why)
		return false
	}
	dir, cleanup, err := a.Checkout(ctx, sources, rehearse.BaseBranch(p))
	if err != nil {
		return unrunnable("no clean checkout of the base branch (" + firstLine(err.Error()) + ")")
	}
	defer cleanup()
	env, prefix, plain, err := a.Tools(dir)
	if err != nil {
		return unrunnable(err.Error())
	}
	if plain {
		fmt.Fprintf(w, "%s: acceptance: the base branch has no mise.toml; running the commands on the plain PATH (declare the tools in mise.toml to pin them)\n", file)
	}
	if why := a.Probe(ctx, dir, env, prefix); why != "" {
		return unrunnable(why)
	}
	if tools := a.Missing(ctx, dir, env, prefix); len(tools) > 0 {
		fmt.Fprintf(w, "%s: acceptance: toolchain not installed here: %s (mise.toml pins it; nothing is installed during the check, the commands run on what is installed)\n", file, strings.Join(tools, ", "))
	}
	if why := a.Prepare(ctx, dir, env, prefix, schema.ProfileOverrides(p)); why != "" {
		return unrunnable(why)
	}
	for _, it := range items {
		out, exit, err := a.Sh(ctx, dir, env, prefix, it.VerifyDetail)
		unmatched := model.NoJSTestRan(it.VerifyDetail, out) // D-644: exit 0 with every test skipped
		switch {
		case err != nil:
			return unrunnable("item " + it.part + it.ID + " could not be started (" + firstLine(err.Error()) + ")")
		case exit == 0 && len(unmatched) > 0:
			fmt.Fprintf(w, "%s: %sacceptance %s: matches no test yet on the base branch (-t %s)\n", file, it.part, it.ID, strings.Join(unmatched, ", "))
		case exit == 0:
			fmt.Fprintf(w, "%s: %sacceptance %s: passes on the base branch\n", file, it.part, it.ID)
		default:
			fmt.Fprintf(w, "%s: %sacceptance %s: fails on the base branch (exit %d); last lines of its output:\n", file, it.part, it.ID, exit)
			for _, l := range rehearse.LastLines(out, rehearse.Tail) {
				fmt.Fprintf(w, "    | %s\n", l)
			}
			fmt.Fprintf(w, "  %s\n", accHint)
		}
	}
	return true
}

// runAcceptance runs the draft's acceptance commands (D-420). Without a
// loaded project setup or a project for the req_id there is no repository to
// check out: the check says it was skipped and why, and does not fail. False:
// the tool environment could not be built, so the check fails.
func runAcceptance(a rehearse.Acc, ctx context.Context, w io.Writer, file string, d model.Draft, eff *schema.Effective, home string) bool {
	if len(commandItems(d)) == 0 {
		return true
	}
	why := ""
	switch {
	case home == "":
		why = "FOREMAN_HOME is not set"
	case eff == nil:
		why = "the project setup is unreadable"
	}
	var p schema.Project
	name := ""
	if why == "" {
		var ok bool
		if name, p, ok = projectNamed(d.ReqID, eff); !ok {
			why = "no project matches req_id " + d.ReqID
		}
	}
	if why != "" {
		fmt.Fprintf(w, "%s: skipped: acceptance commands were not run (%s); no repository to check out\n", file, why)
		return true
	}
	return checkAcceptance(a, ctx, w, file, d, p, []string{session.MirrorDir(home, name), p.RepoPath})
}

// commandItem is a command acceptance with the part label it is shown under.
type commandItem struct {
	model.Acceptance
	part string // "部分 k：" for a bundle (ids restart in every part), else ""
}

// commandItems lists the draft's command-verified acceptances, part by part.
func commandItems(d model.Draft) []commandItem {
	var items []commandItem
	for k, b := range d.Bodies() {
		part := ""
		if d.Parts != nil {
			part = fmt.Sprintf("部分 %d：", k+1)
		}
		for _, o := range b.Spec.Outcome {
			if o.Verify == model.VerifyCommand {
				items = append(items, commandItem{o, part})
			}
		}
	}
	return items
}
