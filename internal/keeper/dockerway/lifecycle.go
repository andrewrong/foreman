package dockerway

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// Stop is `foreman stop` of a docker service (D-478): docker compose stop of
// the service's project on its current release. The containers are kept, so
// Recreate (foreman start) brings the same ones back.
func (w *Way) Stop(ctx context.Context, s *services.Service) error {
	sha := services.CurrentSHA(s)
	if sha == "" {
		return errors.New("还没有部署过的版本，没有容器可停")
	}
	return scrub(s, w.compose(ctx, s, sha, orDefault(w.UpTimeout, DefaultUpTimeout), "stop"))
}

// Restart is Stop, then Recreate: the project comes back on the current release.
func (w *Way) Restart(ctx context.Context, s *services.Service) error {
	if err := w.Stop(ctx, s); err != nil {
		return err
	}
	return w.Recreate(ctx, s)
}

// Logs is `foreman logs` of a docker service (D-478): the last tail lines of
// every container of the project, and with a non-zero since only those logged
// at or after it.
func (w *Way) Logs(ctx context.Context, s *services.Service, tail int, since time.Time) (string, error) {
	sha := services.CurrentSHA(s)
	if sha == "" {
		return "", errors.New("还没有部署过的版本，没有容器日志")
	}
	args := []string{"logs", "--no-color", "--tail", strconv.Itoa(tail)}
	if !since.IsZero() {
		args = append(args, "--since", since.UTC().Format(time.RFC3339))
	}
	out, err := w.composeOut(ctx, s, sha, orDefault(w.UpTimeout, DefaultUpTimeout), args...)
	return out, scrub(s, err)
}
