package deploy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// Live is the answer to "is what was merged live?" for one service.
type Live struct {
	// Known is false when it cannot be told: no build workspace yet (nothing
	// was ever fetched), nothing deployed, or the live commit is not in it.
	Known bool
	// Behind is the number of commits on the deploy branch that the live
	// version lacks, when at least one changed a file that deploys the service;
	// zero means the merged work is live.
	Behind int
}

// LiveState compares the live version of s with the head of its deploy branch
// as the build workspace last fetched it (the keeper fetches at every deploy
// request, so after a merge it is current). It reads the local workspace only:
// `foreman status` must not wait for the network.
func LiveState(ctx context.Context, clk clock.Clock, home string, s *services.Service) Live {
	cur := CurrentSHA(s)
	dir := filepath.Join(home, "keeper", "build", filepath.FromSlash(s.Repo))
	if cur == "" {
		return Live{}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return Live{}
	}
	ctx, cancel := clock.WithTimeout(ctx, clk, 5*time.Second)
	defer cancel()
	rev := "origin/" + s.Ref
	if s.Ref == "" {
		rev = "origin/HEAD"
	}
	target, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return Live{}
	}
	files, known := diffFiles(ctx, dir, cur, target)
	if !known {
		return Live{}
	}
	if len(files) == 0 || !s.Affected(files) {
		return Live{Known: true}
	}
	n, err := git(ctx, dir, "rev-list", "--count", cur+".."+target)
	var count int
	if _, serr := fmt.Sscan(n, &count); err != nil || serr != nil || count == 0 {
		count = 1
	}
	return Live{Known: true, Behind: count}
}

// Text is the owner-facing words for the status line.
func (l Live) Text() string {
	switch {
	case !l.Known:
		return ""
	case l.Behind > 0:
		return fmt.Sprintf("已合并未上线（落后 %d 个提交）", l.Behind)
	}
	return "已上线"
}
