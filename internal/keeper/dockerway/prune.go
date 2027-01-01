package dockerway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// pruneCallTimeout bounds each docker call of a prune.
const pruneCallTimeout = 2 * time.Minute

// PruneConfig is what the owner configured for the prune ([docker_prune] of
// runtime.toml): without Apply a run only reports what it would delete.
type PruneConfig struct {
	Apply    bool
	Interval time.Duration
}

// Candidate is one image a prune deletes (or would delete).
type Candidate struct {
	ID      string   `json:"id"`
	Tags    []string `json:"tags"`
	Size    int64    `json:"size"`
	Project string   `json:"project,omitempty"`
	Failed  bool     `json:"failed,omitempty"`
}

// PruneReport is keeper/docker-prune.json: the last run, for the cadence and
// for the owner to review (D-602).
type PruneReport struct {
	At         time.Time   `json:"at"`
	Applied    bool        `json:"applied"`
	Candidates []Candidate `json:"candidates"`
}

func reportFile(home string) string { return filepath.Join(home, "keeper", "docker-prune.json") }

// ReadPruneReport is the last run's report; false when there was none.
func ReadPruneReport(home string) (PruneReport, bool) {
	var r PruneReport
	raw, err := os.ReadFile(reportFile(home))
	if err != nil || json.Unmarshal(raw, &r) != nil {
		return r, false
	}
	return r, true
}

// Pruner cleans the docker images nobody uses, once per interval (D-602). It
// reads the docker CLI and removes image references, one at a time and never
// forced: it does not stop, restart or remove a container, and does not touch
// the Docker VM.
type Pruner struct {
	Runner Runner
	Clock  clock.Clock
	Home   string
	Config PruneConfig // read once at keeper start; changes need a restart (D-602)
	// Notify tells the owner (Chinese); Logf is the keeper's log.
	Notify func(string)
	Logf   func(string, ...any)

	retryAt time.Time // after a failed plan: not again before this, whatever the cadence
}

// pruneRetry is how long a prune waits after docker could not be read.
const pruneRetry = time.Hour

type pImage struct {
	ID      string
	Created time.Time
	Size    int64
	Tags    []string
	Arch    string
	Layers  []string // RootFS layer digests, base first
}

// Poll is run by the keeper each round; it does something only when the
// interval since the last run has passed. A failure is logged, never raised.
func (p *Pruner) Poll(ctx context.Context, all []*services.Service) {
	cfg := p.Config
	now := p.Clock.Now()
	if last, ok := ReadPruneReport(p.Home); ok && now.Sub(last.At) < cfg.Interval || now.Before(p.retryAt) {
		return
	}
	cands, err := p.plan(ctx, all)
	if err != nil {
		p.Logf("keeper: docker prune: nothing deleted, %v", err)
		p.retryAt = now.Add(pruneRetry)
		return
	}
	rep := PruneReport{At: now, Applied: cfg.Apply, Candidates: cands}
	if !cfg.Apply {
		for _, c := range cands {
			p.Logf("keeper: docker prune: would delete image %s tags=[%s] size=%d project=%s", c.ID, strings.Join(c.Tags, ","), c.Size, c.Project)
		}
		p.save(rep)
		if len(cands) > 0 {
			p.Notify(dryRunNotice(cands))
		}
		return
	}
	for i := range rep.Candidates {
		c := &rep.Candidates[i]
		if err := p.remove(ctx, *c); err != nil {
			c.Failed = true
			p.Logf("keeper: docker prune: failed to delete image %s tags=[%s] size=%d project=%s: %v", c.ID, strings.Join(c.Tags, ","), c.Size, c.Project, err)
			continue
		}
		p.Logf("keeper: docker prune: deleted image %s tags=[%s] size=%d project=%s", c.ID, strings.Join(c.Tags, ","), c.Size, c.Project)
	}
	p.save(rep)
	if len(cands) > 0 {
		p.Notify(appliedNotice(rep.Candidates))
	}
}

func (p *Pruner) save(r PruneReport) {
	raw, _ := json.MarshalIndent(r, "", "  ")
	if err := os.MkdirAll(filepath.Dir(reportFile(p.Home)), 0o755); err == nil {
		if err = os.WriteFile(reportFile(p.Home), raw, 0o644); err != nil {
			p.Logf("keeper: docker prune: report not written: %v", err)
		}
	}
}

// remove deletes the candidate: each tag reference (the image goes with its
// last tag), or the id of an untagged image. docker itself refuses an image a
// container still uses.
func (p *Pruner) remove(ctx context.Context, c Candidate) error {
	refs := c.Tags
	if len(refs) == 0 {
		refs = []string{c.ID}
	}
	for _, ref := range refs {
		out, err := p.run(ctx, "image", "rm", ref)
		if err != nil {
			return fmt.Errorf("%s: %s", ref, tail(out, 200))
		}
	}
	return nil
}

func (p *Pruner) run(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := clock.WithTimeout(ctx, p.Clock, pruneCallTimeout)
	defer cancel()
	return p.Runner.Run(ctx, Cmd{Args: args})
}

// plan lists what a run would delete. Any doubt (a docker call that fails, a
// line it cannot read) is an error: nothing is deleted then.
func (p *Pruner) plan(ctx context.Context, all []*services.Service) ([]Candidate, error) {
	imgs, err := p.images(ctx)
	if err != nil {
		return nil, err
	}
	used, err := p.usedImages(ctx)
	if err != nil {
		return nil, err
	}
	keep := keptVersions(all, imgs)
	owner := map[string]string{} // repository -> service
	for _, s := range all {
		if s.Way == "docker" && s.Image != "" {
			owner[s.Image] = s.Name
		}
	}
	var out []Candidate
	for _, im := range imgs {
		if used[im.ID] || keep[im.ID] {
			continue
		}
		project := ""
		for _, t := range im.Tags {
			if n, ok := owner[repoOf(t)]; ok {
				project = n
			}
		}
		if len(im.Tags) > 0 && project == "" {
			continue // a tagged image of nobody's project: keep
		}
		if len(im.Tags) == 0 {
			if why := untaggedNeeded(im, imgs, used); why != "" {
				p.Logf("keeper: docker prune: kept untagged image %s size=%d: %s", im.ID, im.Size, why)
				continue
			}
		}
		out = append(out, Candidate{ID: im.ID, Tags: im.Tags, Size: im.Size, Project: project})
	}
	return out, nil
}

// untaggedNeeded says why an untagged image stays although no container uses it
// ("" when it may go, D-725). docker refuses to remove a classic parent, but not
// an image of the containerd store that another one's content belongs to, so it
// is compared with every tagged or used image: the same leading layers mean a
// parent or a platform child; an attestation is no runnable image.
func untaggedNeeded(im pImage, imgs []pImage, used map[string]bool) string {
	if im.Arch == "" || im.Arch == "unknown" || len(im.Layers) == 0 {
		return "not a runnable image (may belong to another, such as an attestation)"
	}
	for _, o := range imgs {
		if (len(o.Tags) > 0 || used[o.ID]) && len(o.Layers) >= len(im.Layers) && slices.Equal(o.Layers[:len(im.Layers)], im.Layers) {
			return "its layers are part of image " + o.ID + " " + strings.Join(o.Tags, ",")
		}
	}
	return ""
}

// keptVersions is the ids of the images that stay for each deployed docker
// service: its current version and the previous one (run/prev_good; without
// it the newest other image of the repository). A service that never deployed
// has no known versions, so all its images stay.
func keptVersions(all []*services.Service, imgs []pImage) map[string]bool {
	keep := map[string]bool{}
	for _, s := range all {
		if s.Way == "docker" && s.Image != "" {
			keepService(keep, s, imgs)
		}
	}
	return keep
}

func hasTag(im pImage, ok func(string) bool) bool { return slices.ContainsFunc(im.Tags, ok) }

// keepService marks the images of one docker service that stay.
func keepService(keep map[string]bool, s *services.Service, imgs []pImage) {
	var mine []pImage
	for _, im := range imgs {
		if hasTag(im, func(t string) bool { return repoOf(t) == s.Image }) {
			mine = append(mine, im)
		}
	}
	cur := services.CurrentSHA(s)
	if cur == "" {
		for _, im := range mine {
			keep[im.ID] = true
		}
		return
	}
	want := map[string]bool{ImageTag(s, cur): true}
	prev := services.ReadTrim(filepath.Join(s.Dir, "run", "prev_good"))
	if prev != "" && prev != cur {
		want[ImageTag(s, prev)] = true
	}
	var curID string
	for _, im := range mine {
		if hasTag(im, func(t string) bool { return want[t] }) {
			keep[im.ID] = true
		}
		if slices.Contains(im.Tags, ImageTag(s, cur)) {
			curID = im.ID
		}
	}
	if prev == "" || prev == cur {
		if id := newestOther(mine, curID); id != "" {
			keep[id] = true
		}
	}
}

// newestOther is the id of the most recently created image except skip.
func newestOther(imgs []pImage, skip string) string {
	slices.SortFunc(imgs, func(a, b pImage) int { return cmp.Compare(b.Created.UnixNano(), a.Created.UnixNano()) })
	for _, im := range imgs {
		if im.ID != skip {
			return im.ID
		}
	}
	return ""
}

func repoOf(tag string) string {
	if i := strings.LastIndex(tag, ":"); i > strings.LastIndex(tag, "/") {
		return tag[:i]
	}
	return tag
}

const imageFormat = `{{.Id}}|{{.Created}}|{{.Size}}|{{json .RepoTags}}|{{.Architecture}}|{{json .RootFS.Layers}}`

// images lists the images docker lists by default and, as Docker 29 leaves them
// out of that, the untagged ones that no other image is built on (D-725).
func (p *Pruner) images(ctx context.Context) ([]pImage, error) {
	var ids []string
	for _, filter := range [][]string{nil, {"--filter", "dangling=true"}} {
		out, err := p.run(ctx, append([]string{"image", "ls", "-q", "--no-trunc"}, filter...)...)
		if err != nil {
			return nil, fmt.Errorf("docker image ls: %w: %s", err, tail(out, 200))
		}
		ids = append(ids, strings.Fields(out)...)
	}
	ids = uniq(ids)
	if len(ids) == 0 {
		return nil, nil
	}
	out, err := p.run(ctx, append([]string{"image", "inspect", "--format", imageFormat}, ids...)...)
	if err != nil {
		return nil, fmt.Errorf("docker image inspect: %w: %s", err, tail(out, 200))
	}
	var imgs []pImage
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.SplitN(strings.TrimSpace(line), "|", 6)
		if len(f) != 6 {
			return nil, fmt.Errorf("docker image inspect: unexpected line %q", line)
		}
		created, err1 := time.Parse(time.RFC3339Nano, f[1])
		size, err2 := strconv.ParseInt(f[2], 10, 64)
		var tags, layers []string
		err3 := json.Unmarshal([]byte(f[3]), &tags)
		err4 := json.Unmarshal([]byte(f[5]), &layers)
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			return nil, fmt.Errorf("docker image inspect: line %q: %w", line, err)
		}
		tags = slices.DeleteFunc(tags, func(t string) bool { return strings.Contains(t, "<none>") })
		imgs = append(imgs, pImage{ID: f[0], Created: created, Size: size, Tags: tags, Arch: f[4], Layers: layers})
	}
	return imgs, nil
}

// usedImages is the ids of the images any container (running, stopped or
// otherwise) was created from.
func (p *Pruner) usedImages(ctx context.Context) (map[string]bool, error) {
	out, err := p.run(ctx, "ps", "-a", "-q", "--no-trunc")
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w: %s", err, tail(out, 200))
	}
	used := map[string]bool{}
	ids := uniq(strings.Fields(out))
	if len(ids) == 0 {
		return used, nil
	}
	out, err = p.run(ctx, append([]string{"container", "inspect", "--format", "{{.Image}}"}, ids...)...)
	if err != nil {
		return nil, fmt.Errorf("docker container inspect: %w: %s", err, tail(out, 200))
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		img := strings.TrimSpace(line)
		if img == "" {
			return nil, fmt.Errorf("docker container inspect: unexpected line %q", line)
		}
		used[img] = true
	}
	return used, nil
}

func uniq(ss []string) []string {
	slices.Sort(ss)
	return slices.Compact(ss)
}

func total(cs []Candidate) (n int64) {
	for _, c := range cs {
		n += c.Size
	}
	return n
}

func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }

func describe(c Candidate) string {
	name := strings.Join(c.Tags, "、")
	if name == "" {
		name = "无标签（" + c.ID + "）"
	}
	if c.Project != "" {
		name += "（项目 " + c.Project + "）"
	}
	return "- " + name + "  " + megabytes(c.Size)
}

func dryRunNotice(cs []Candidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "docker 镜像清理（试运行，没有删除任何东西）：按规则有 %d 个没人用的镜像可删，共约 %s。每个项目保留当前版本与上一版，正在运行或有容器的镜像一律不动。\n", len(cs), megabytes(total(cs)))
	for _, c := range cs {
		b.WriteString(describe(c) + "\n")
	}
	b.WriteString("确认无误后，在 runtime.toml 写 [docker_prune] apply = true 并重启 keeper，下次定时运行才会真正删除。")
	return b.String()
}

func appliedNotice(cs []Candidate) string {
	var ok, failed []Candidate
	for _, c := range cs {
		if c.Failed {
			failed = append(failed, c)
		} else {
			ok = append(ok, c)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "docker 镜像清理已执行：删除了 %d 个没人用的镜像，释放约 %s", len(ok), megabytes(total(ok)))
	if len(failed) > 0 {
		fmt.Fprintf(&b, "；另有 %d 个删除失败（见 keeper 日志）", len(failed))
	}
	b.WriteString("。\n")
	for _, c := range ok {
		b.WriteString(describe(c) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
