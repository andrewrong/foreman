package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// bodyCheck runs pr.body_check on the body that is about to be sent (D-165). A
// failing body is a defect of what foreman generates (the goal, pr.body_append
// and the PR-Body trailers), not of the code, so it is never turned into an
// l1_fail for the coder: the requirement is held for the owner. Running the
// template again would give the same body (it is a pure function of the
// requirement and the commits), so there is no retry. A command that cannot be
// run is held with its own wording: it is the environment, not the body.
func bodyCheck(ctx context.Context, env Env, r Request, pr *ops.PR, head, body string) error {
	if len(r.BodyCheck) == 0 || (pr != nil && SameBody(pr.Body, body)) { // only a body about to be sent is checked
		return nil
	}
	if env.BodyCheck == nil {
		return model.NeedsAction("项目配置了 pr.body_check，但 foremand 没有接好运行它的环境；请联系开发会话", errors.New("integrate: pr.body_check without a runner"))
	}
	res, err := env.BodyCheck(ctx, r.BodyCheck, head, body)
	if err != nil {
		return model.NeedsAction("pr.body_check 命令无法运行（"+r.BodyCheck[0]+"），这是环境或配置问题，不是 PR 正文的问题；"+
			"请检查命令是否存在、能否在沙箱里运行，改好后用 foreman resume 继续", fmt.Errorf("integrate: pr.body_check: %w", err))
	}
	if res.Passed {
		return nil
	}
	return model.NeedsAction(fmt.Sprintf("拉取请求正文没有通过项目的 pr.body_check（%s，退出码 %d）；PR 尚未创建或更新。"+
		"正文由程序按需求目标、pr.body_append 和提交里的 PR-Body 行生成，不会交给模型重写。"+
		"请对照输出修改项目配置的 pr.body_append（配置热加载，无需重启）或查看相关提交的 PR-Body 行，然后用 foreman resume 继续。\n检查输出：\n%s",
		strings.Join(r.BodyCheck, " "), res.Code, res.Output), fmt.Errorf("integrate: pr.body_check exit %d", res.Code))
}
