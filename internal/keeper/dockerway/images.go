package dockerway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// pullable lists the images of the service's compose file that are pulled, not
// built, and named by tag (D-476).
func (w *Way) pullable(ctx context.Context, s *services.Service) ([]string, error) {
	out, err := w.composeOut(ctx, s, services.CurrentSHA(s), orDefault(w.UpTimeout, DefaultUpTimeout), "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	i := strings.Index(out, "{") // compose may print warnings first
	if i < 0 {
		return nil, errors.New("docker compose config 没有输出")
	}
	var cfg struct {
		Services map[string]struct {
			Image string          `json:"image"`
			Build json.RawMessage `json:"build"`
		} `json:"services"`
	}
	if err := json.NewDecoder(strings.NewReader(out[i:])).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("docker compose config 输出无法解析：%v", err)
	}
	seen := map[string]bool{}
	var refs []string
	for _, svc := range cfg.Services {
		if svc.Image != "" && len(svc.Build) == 0 && !strings.Contains(svc.Image, "@") && !seen[svc.Image] {
			seen[svc.Image] = true
			refs = append(refs, svc.Image)
		}
	}
	sort.Strings(refs)
	return refs, nil
}

// PendingImages lists "ref@digest" for each pulled image of the service whose
// tag now has another digest at the registry than the local image. It asks the
// docker CLI only, without logging in: an image it cannot look up is skipped
// and named in the error, alongside whatever was found.
func (w *Way) PendingImages(ctx context.Context, s *services.Service) ([]string, error) {
	refs, err := w.pullable(ctx, s)
	var pending []string
	for _, ref := range refs {
		out, lerr := w.Runner.Run(ctx, Cmd{Args: []string{"image", "inspect", "--format", "{{json .RepoDigests}}", ref}})
		var local []string
		if lerr != nil || json.Unmarshal([]byte(out), &local) != nil || len(local) == 0 {
			continue // not pulled here: nothing to compare with
		}
		out, rerr := w.Runner.Run(ctx, Cmd{Args: []string{"buildx", "imagetools", "inspect", ref, "--format", "{{.Manifest.Digest}}"}})
		digest := strings.TrimSpace(out)
		if rerr != nil || !strings.HasPrefix(digest, "sha256:") {
			err = errors.Join(err, fmt.Errorf("镜像 %s 无法在仓库查询：%s", ref, tail(out, 120)))
			continue
		}
		known := false
		for _, l := range local {
			known = known || strings.HasSuffix(l, "@"+digest)
		}
		if !known {
			pending = append(pending, ref+"@"+digest)
		}
	}
	return pending, err
}

// UpgradeImages pulls the images of items ("ref@digest") and recreates the
// service's project on them. When the pull or the recreate fails, the images
// that were replaced are tagged back and the project recreated on them; the
// error says whether that worked.
func (w *Way) UpgradeImages(ctx context.Context, s *services.Service, items []string) error {
	var refs []string
	old := map[string]string{}
	for _, it := range items {
		ref, _, _ := strings.Cut(it, "@")
		refs = append(refs, ref)
		out, err := w.Runner.Run(ctx, Cmd{Args: []string{"image", "inspect", "--format", "{{.Id}}", ref}})
		if err != nil {
			return fmt.Errorf("读不到镜像 %s 现在的版本：%s", ref, tail(out, 200))
		}
		old[ref] = strings.TrimSpace(out)
	}
	if err := w.pull(ctx, refs); err != nil {
		if perr := w.putBack(ctx, old); perr != nil {
			return fmt.Errorf("%w；回滚也失败，请立即检查：%v", err, perr)
		}
		return err // the containers still run what they ran
	}
	err := w.Recreate(ctx, s)
	if err == nil {
		return nil
	}
	err = fmt.Errorf("新镜像没能启动：%w", err)
	if perr := w.putBack(ctx, old); perr != nil {
		return fmt.Errorf("%w；回滚也失败，请立即检查：%v", err, perr)
	}
	if rerr := w.Recreate(ctx, s); rerr != nil {
		return fmt.Errorf("%w；回滚也失败，请立即检查：%v", err, rerr)
	}
	return fmt.Errorf("%w；已回滚到旧镜像", err)
}

// putBack tags each ref with the image id it had before, where it changed.
func (w *Way) putBack(ctx context.Context, old map[string]string) error {
	for ref, id := range old {
		if out, err := w.Runner.Run(ctx, Cmd{Args: []string{"image", "inspect", "--format", "{{.Id}}", ref}}); err == nil && strings.TrimSpace(out) == id {
			continue // never replaced
		}
		if out, err := w.Runner.Run(ctx, Cmd{Args: []string{"tag", id, ref}}); err != nil {
			return fmt.Errorf("%s：%s", ref, tail(out, 200))
		}
	}
	return nil
}

func (w *Way) pull(ctx context.Context, refs []string) error {
	for _, ref := range refs {
		ctx, cancel := clock.WithTimeout(ctx, w.Clock, orDefault(w.BuildTimeout, DefaultBuildTimeout))
		out, err := w.Runner.Run(ctx, Cmd{Args: []string{"pull", ref}})
		cancel()
		if err != nil {
			return fmt.Errorf("拉取镜像 %s 失败：%v：%s", ref, err, tail(out, 200))
		}
	}
	return nil
}
