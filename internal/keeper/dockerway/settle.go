package dockerway

import (
	"context"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// settle waits until the compose project has been healthy for settle_ok
// consecutive polls within settle_wait (D-345). Every poll first reads the
// container state, then, if all is well and a health URL is declared, its
// status code:
//   - exited, dead or unhealthy: fail at once;
//   - restarting, health starting, or a restart count above the last poll:
//     not healthy, the streak starts again;
//   - no container at all: fail at once.
func (w *Way) settle(ctx context.Context, s *services.Service) error {
	restarts := map[string]int{}
	if cs, err := w.containers(ctx, s); err == nil {
		for _, c := range cs {
			restarts[c.Name] = c.Restarts
		}
	}
	polls := max(int(s.SettleWait/s.SettleEvery), s.SettleOK)
	ok := 0
	for range polls {
		if err := w.wait(ctx, s.SettleEvery); err != nil {
			return err
		}
		good, err := w.pollOnce(ctx, s, restarts)
		if err != nil {
			return err
		}
		if !good {
			ok = 0
			continue
		}
		ok++
		if ok >= s.SettleOK {
			return nil
		}
	}
	return errors.New("健康检查未连续通过")
}

// pollOnce reports whether this poll counts as healthy; a non-nil error is a
// failure that ends the settle at once.
func (w *Way) pollOnce(ctx context.Context, s *services.Service, restarts map[string]int) (bool, error) {
	cs, err := w.containers(ctx, s)
	if err != nil {
		return false, nil // docker did not answer: a bad poll, not a verdict
	}
	if len(cs) == 0 {
		return false, errors.New("compose 项目没有任何容器")
	}
	good := true
	for _, c := range cs {
		switch {
		case c.State == "exited" || c.State == "dead":
			return false, fmt.Errorf("容器 %s 已退出（%s）", c.Name, c.State)
		case c.Health == "unhealthy":
			return false, fmt.Errorf("容器 %s 健康检查失败（unhealthy）", c.Name)
		}
		if prev, seen := restarts[c.Name]; seen && c.Restarts > prev {
			good = false
		}
		restarts[c.Name] = c.Restarts
		if c.State != "running" || c.Health == "starting" {
			good = false
		}
	}
	if good && s.Health != "" && !w.healthy(ctx, s.Health) {
		good = false
	}
	return good, nil
}
