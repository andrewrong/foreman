package failure

import (
	"context"
	"fmt"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// Gitleaks is the startup check of the privacy gate's second scanner (D-704).
// work is work.db, where main_notes lives.
type Gitleaks struct {
	Work  *sqlite.DB
	Clock clock.Clock
	Logf  func(format string, args ...any)
}

// Check says whether the daemon finds the pinned gitleaks installed. A missing
// one is also a note for the owner; it stops nothing by itself.
func (g Gitleaks) Check(ctx context.Context) recover.Check {
	bin, err := leaks.Binary(ctx)
	if err == nil {
		return recover.Check{Name: "gitleaks", OK: true, Detail: bin + " " + leaks.Version}
	}
	c := recover.Check{Name: "gitleaks", Detail: fmt.Sprintf("找不到 gitleaks %s，隐私门禁可能无法运行，需求会在 check 阶段失败；请执行 mise install gitleaks@%s 后重启 foremand：%v", leaks.Version, leaks.Version, err)}
	noteOnce(ctx, g.Work, g.Clock, g.Logf, c)
	return c
}
