package dockerway

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

const (
	projectLabel = "com.docker.compose.project"
	workdirLabel = "com.docker.compose.project.working_dir"
)

// container is what keeper reads of one container of the compose project.
type container struct {
	Name     string
	State    string // running, restarting, exited, dead, ...
	Health   string // healthy, unhealthy, starting; "" without a health check
	Restarts int
	WorkDir  string // the compose working directory the container was created from
}

// containers lists every container (running or not) of the service's compose
// project, through docker ps and docker inspect.
func (w *Way) containers(ctx context.Context, s *services.Service) ([]container, error) {
	out, err := w.Runner.Run(ctx, Cmd{Args: []string{"ps", "-a", "-q", "--filter", "label=" + projectLabel + "=" + s.Name}})
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w: %s", err, tail(out, 200))
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return nil, nil
	}
	format := `{{.Name}}|{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|{{.RestartCount}}|{{index .Config.Labels "` + workdirLabel + `"}}`
	out, err = w.Runner.Run(ctx, Cmd{Args: append([]string{"inspect", "--format", format}, ids...)})
	if err != nil {
		return nil, fmt.Errorf("docker inspect: %w: %s", err, tail(out, 200))
	}
	var cs []container
	if strings.TrimSpace(out) == "" { // every container went away between ps and inspect
		return nil, nil
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.SplitN(strings.TrimSpace(line), "|", 5)
		if len(f) != 5 {
			return nil, fmt.Errorf("docker inspect: unexpected line %q", line)
		}
		n, _ := strconv.Atoi(f[3])
		cs = append(cs, container{Name: strings.TrimPrefix(f[0], "/"), State: f[1], Health: f[2], Restarts: n, WorkDir: f[4]})
	}
	return cs, nil
}

// conflict refuses a deploy beside containers of this compose project that
// were not created from one of this service's releases (crew's app/ directory,
// say): compose would take them over silently. The owner's explicit takeover
// lifts the refusal.
func (w *Way) conflict(ctx context.Context, s *services.Service, takeover bool) error {
	if takeover {
		return nil
	}
	cs, err := w.containers(ctx, s)
	if err != nil {
		return err
	}
	roots := []string{filepath.Join(s.Dir, "releases")}
	if real, err := filepath.EvalSymlinks(roots[0]); err == nil && real != roots[0] {
		roots = append(roots, real)
	}
	for _, c := range cs {
		if !underAny(c.WorkDir, roots) {
			return fmt.Errorf("compose 项目 %s 已有不属于本服务 releases 的容器 %s（工作目录 %q）；确认接管后执行 foreman deploy %s --takeover",
				s.Name, c.Name, c.WorkDir, s.Name)
		}
	}
	return nil
}

// verifyWorkDir fails unless every container of the compose project was created
// from the release directory rel: a takeover that left one in the old directory
// has not taken over (D-615).
func (w *Way) verifyWorkDir(ctx context.Context, s *services.Service, rel string) error {
	cs, err := w.containers(ctx, s)
	if err != nil {
		return err
	}
	roots := []string{rel}
	if real, err := filepath.EvalSymlinks(rel); err == nil && real != rel {
		roots = append(roots, real)
	}
	for _, c := range cs {
		if !underAny(c.WorkDir, roots) {
			return fmt.Errorf("接管后容器 %s 仍不在本次 release 目录（工作目录 %q，应为 %s）", c.Name, c.WorkDir, rel)
		}
	}
	return nil
}

func underAny(dir string, roots []string) bool {
	if dir == "" {
		return false
	}
	dir = filepath.Clean(dir)
	for _, r := range roots {
		if rel, err := filepath.Rel(r, dir); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}
