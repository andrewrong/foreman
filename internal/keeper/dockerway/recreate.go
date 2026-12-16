package dockerway

import (
	"context"
	"errors"
	"strings"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// Recreate brings the service's compose project up again on the release that is
// current, so containers whose interpolated config changed (a new env value,
// D-474) are recreated and the others are left alone. Nothing is built and no
// other project is touched. A value of the service's env is never part of the
// returned error: compose output may echo it.
func (w *Way) Recreate(ctx context.Context, s *services.Service) error {
	sha := services.CurrentSHA(s)
	if sha == "" {
		return errors.New("还没有部署过的版本，无法重新创建容器")
	}
	err := w.compose(ctx, s, sha, orDefault(w.UpTimeout, DefaultUpTimeout), "up", "-d", "--no-build")
	if err == nil {
		err = w.settle(ctx, s)
	}
	return scrub(s, err)
}

// scrub returns err with every value of the service's env replaced by "***"
// (nil stays nil): compose output may echo them.
func scrub(s *services.Service, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, v := range s.Env {
		if v != "" {
			msg = strings.ReplaceAll(msg, v, "***")
		}
	}
	return errors.New(msg)
}
