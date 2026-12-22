package toolwire

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy/toolchain"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// The matrix (D-560) is display only: it reads the mirrors that are already
// fetched (git objects on disk), the lock table and the available records. It
// starts no fetch and no mise.

const (
	matrixSource   = "各项目已拉取的默认分支上的 mise.toml（项目根目录，只看 mise 声明的工具；CI 文件、go.mod、packageManager 等其他写法不在此表）"
	projectTimeout = 5 * time.Second // per project; one slow mirror must not hold the others
	maxMiseFile    = 256 << 10
)

// ProjectSource is one project's fetched default branch, read without a checkout.
type ProjectSource struct {
	Name       string
	Head       func(ctx context.Context) (string, error)
	TreeFiles  func(ctx context.Context, sha string) ([]string, error)
	Blob       func(ctx context.Context, sha, path string) (string, error)
	LastUpdate func() time.Time // the last successful fetch of the mirror; zero if none since start
	StaleAfter time.Duration    // older than this the data may be old (Mirror.StaleAfter)
}

// SourceOf adapts a mirror; head names how the project's branch commit is found.
func SourceOf(name string, m *session.Mirror, head func(ctx context.Context) (string, error)) ProjectSource {
	return ProjectSource{Name: name, Head: head, TreeFiles: m.TreeFiles, Blob: m.Blob, LastUpdate: m.LastUpdate, StaleAfter: m.StaleAfter()}
}

// Matrix is the project x tool table: each tool's locked version and available
// upgrade, and what each project's default branch declares. A project that
// cannot be read is one row of 读不到; the others are still answered.
func (v *Views) Matrix(ctx context.Context) (server.ToolVersions, error) {
	rows, err := v.Store.List()
	if err != nil {
		return server.ToolVersions{}, err
	}
	locks := map[string]toolver.Row{}
	for _, r := range rows {
		locks[r.Tool] = r
	}
	out := server.ToolVersions{Source: matrixSource}
	if v.Watch != nil {
		if at := v.Watch.Status().CheckedAt; !at.IsZero() {
			out.CheckedAt = at.UTC().Format(time.RFC3339)
		}
	}
	for _, tool := range toolver.Tools() {
		col := server.ToolLock{Tool: tool}
		if r, ok := locks[tool]; ok {
			col.Locked, col.LockedAt = r.Version, r.Seen.UTC().Format(time.RFC3339)
		}
		a, ok, err := v.Store.Available(tool)
		if err != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("读不到 %s 的新版记录：%v", tool, err))
		} else if ok {
			col.Available, col.AvailableSince = a.Version, a.FirstSeen.UTC().Format(time.RFC3339)
		}
		out.Tools = append(out.Tools, col)
	}
	var srcs []ProjectSource
	if v.Projects != nil {
		srcs = v.Projects()
	}
	out.Projects = make([]server.ToolProject, len(srcs))
	var wg sync.WaitGroup
	for i, src := range srcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := clock.WithTimeout(ctx, v.Clock, projectTimeout)
			defer cancel()
			out.Projects[i] = v.readGuarded(pctx, src, out.Tools)
		}()
	}
	wg.Wait()
	return out, nil
}

// readGuarded is readProject that cannot take the daemon down: a panic while
// reading one project is logged and shows that project as unreadable.
func (v *Views) readGuarded(ctx context.Context, src ProjectSource, cols []server.ToolLock) (p server.ToolProject) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if v.Logf != nil {
			v.Logf("tool versions: reading project %s panicked: %v", src.Name, r)
		}
		err := fmt.Errorf("读取时出了内部错误：%v", r)
		p = server.ToolProject{Project: src.Name, Error: err.Error()}
		for _, col := range cols {
			p.Cells = append(p.Cells, cellOf(col, nil, err))
		}
	}()
	return v.readProject(ctx, src, cols)
}

func (v *Views) readProject(ctx context.Context, src ProjectSource, cols []server.ToolLock) server.ToolProject {
	p := server.ToolProject{Project: src.Name}
	if last := src.LastUpdate(); last.IsZero() {
		p.StaleNote = "自 foremand 启动以来还没有成功拉取过这个项目，数据可能是旧的"
	} else {
		p.FetchedAt = last.UTC().Format(time.RFC3339)
		if v.Clock.Now().Sub(last) > src.StaleAfter {
			p.StaleNote = "最近一次成功拉取在 " + last.Format(timeLayout) + "，数据可能是旧的"
		}
	}
	decls, head, err := declarations(ctx, src)
	p.Head = head
	if err != nil {
		p.Error = err.Error()
	}
	for _, col := range cols {
		p.Cells = append(p.Cells, cellOf(col, decls, err))
	}
	return p
}

// declarations reads the root mise files of the default branch head, in the
// order mise reads them; the first file that declares a tool wins.
func declarations(ctx context.Context, src ProjectSource) (decls []map[string]string, head string, err error) {
	head, err = src.Head(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("读不到默认分支：%s", oneLine(err))
	}
	files, err := src.TreeFiles(ctx, head)
	if err != nil {
		return nil, head, fmt.Errorf("读不到文件列表：%s", oneLine(err))
	}
	for _, f := range launch.MiseProjectFiles() {
		if !slices.Contains(files, f) {
			continue
		}
		raw, err := src.Blob(ctx, head, f)
		if err != nil {
			return nil, head, fmt.Errorf("读不到 %s：%s", f, oneLine(err))
		}
		if len(raw) > maxMiseFile {
			return nil, head, fmt.Errorf("%s 过大（超过 %d KB），未读取", f, maxMiseFile>>10)
		}
		d, err := toolchain.Declared(raw)
		if err != nil {
			return nil, head, fmt.Errorf("%s 无法解析：%s", f, oneLine(err))
		}
		decls = append(decls, d)
	}
	return decls, head, nil
}

func oneLine(err error) string {
	s, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	if len([]rune(s)) > 160 {
		s = string([]rune(s)[:160]) + "…"
	}
	return s
}

// cellOf classifies one tool of one project. Only a plain version equal to the
// locked one is same; "1.27", "latest" or a missing version is differs with a
// note, never same. readErr set means nothing was read: unreadable, never
// same or undeclared.
func cellOf(col server.ToolLock, decls []map[string]string, readErr error) server.ToolCell {
	c := server.ToolCell{Tool: col.Tool}
	if readErr != nil {
		c.State, c.Detail = server.CellUnreadable, readErr.Error()
		return c
	}
	declared, found := "", false
	for _, d := range decls {
		if ver, ok := d[col.Tool]; ok {
			declared, found = ver, true
			break
		}
	}
	c.Declared = declared
	switch {
	case !found:
		c.State = server.CellUndeclared
	case col.Locked == "":
		c.State, c.Detail = server.CellUnlocked, "版本表还没有锁定这个工具"
	case toolmise.SameVersion(declared, col.Locked):
		c.State = server.CellSame
	case declared == "":
		c.State, c.Detail = server.CellDiffers, "声明了工具但没写版本，锁定版本是 "+col.Locked
	default:
		c.State, c.Detail = server.CellDiffers, "与锁定版本 "+col.Locked+" 不同"
		if !toolmise.IsPlainVersion(declared) || strings.Count(declared, ".") < 2 {
			c.Detail = "不是精确版本号，不算与锁定版本 " + col.Locked + " 一致"
		}
	}
	return c
}
