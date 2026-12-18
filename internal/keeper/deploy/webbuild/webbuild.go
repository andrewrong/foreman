// Package webbuild is the keeper's part of the web console (D-490): the
// built-in foreman-web service declaration and the pre-build step that builds
// web/ with pnpm when its sources changed. deploy knows only the PreBuild hook;
// cmd/foreman wires a Builder into it.
package webbuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/deploy/toolchain"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// Name is the service name under which keeper runs `foreman web`.
const Name = "foreman-web"

// HashFile records, inside web/dist, the hash of the web sources the dist was
// built from. dist is not committed, so the keeper builds it.
const HashFile = ".source-sha256"

// DefaultTimeout bounds one web build.
const DefaultTimeout = 15 * time.Minute

// Service is the built-in declaration of the web console process: the same
// build as foremand (one go build, shared), run as `foreman web`, healthy when
// /healthz of web.listen answers. It is declared whenever the foreman project is.
func Service(home, repo, listen string) *services.Service {
	s := &services.Service{
		Name: Name, Way: "host", Repo: repo, Ref: deploy.SelfRef,
		Build:     []string{"go", "build", "-o", "bin/foreman", "./cmd/foreman"},
		Artifacts: []string{"bin/foreman"},
		Run:       []string{"./bin/foreman", "web"},
		Health:    "http://" + listen + "/healthz",
		Boot:      true, Deploy: "auto", ShareBuild: true,
		SettleWaitS: "30s", SettleEveryS: "5s", SettleOK: 3,
		Tailnet: services.Tailnet{On: true}, // https on the port of listen (D-511)
	}
	if err := s.Finish(home); err != nil {
		panic(err) // the declaration above is constant; listen was validated by config
	}
	return s
}

// Builder builds web/ of one repository before the go build embeds it.
type Builder struct {
	Repo    string // the repository whose web/ is built; others are skipped
	Clock   clock.Clock
	Timeout time.Duration // 0: DefaultTimeout
}

// skip reports build output directories under web/.
func skip(name string) bool { return name == "dist" || name == "node_modules" || name == ".vite" }

// SourceHash is the hash of every file under web except build output.
func SourceHash(web string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(web, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if skip(e.Name()) && p != web {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(web, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), len(b))
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

// PreBuild is the deploy.Deployer.PreBuild hook. When svc builds the web
// repository, dir has web/package.json, and the hash of web/'s sources differs
// from the recorded one (or dist/index.html is missing), it runs `pnpm install
// --frozen-lockfile && pnpm build` in web/. A failure is not fatal: the binary
// then embeds the "not built" page and the hash is not recorded, so the next
// deploy tries again.
func (b *Builder) PreBuild(ctx context.Context, svc *services.Service, dir, mise string, env []string, notify func(string, ...any)) {
	if b.Repo == "" || svc.Repo != b.Repo {
		return
	}
	web := filepath.Join(dir, "web")
	if _, err := os.Stat(filepath.Join(web, "package.json")); err != nil {
		return
	}
	sum, err := SourceHash(web)
	if err != nil {
		notify("服务 %s 的 web 源码无法读取：%v", svc.Name, err)
		return
	}
	hashPath := filepath.Join(web, "dist", HashFile)
	_, built := os.Stat(filepath.Join(web, "dist", "index.html"))
	if old, _ := os.ReadFile(hashPath); built == nil && strings.TrimSpace(string(old)) == sum {
		return
	}
	if err := b.run(ctx, web, mise, env); err != nil {
		notify("服务 %s 的 web 前端构建失败（继续部署，页面将显示未构建）：%v", svc.Name, err)
		return
	}
	if err := os.WriteFile(hashPath, []byte(sum+"\n"), 0o644); err != nil {
		notify("服务 %s 的 web 构建记录写入失败：%v", svc.Name, err)
	}
}

func (b *Builder) run(ctx context.Context, web, mise string, env []string) error {
	timeout := b.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := clock.WithTimeout(ctx, b.Clock, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, mise, "exec", "--", "sh", "-c", "pnpm install --frozen-lockfile && pnpm build")
	cmd.Dir = web
	cmd.Env = toolchain.Env(env)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("超过 %s：%s", timeout, tail(out.String(), 300))
		}
		return fmt.Errorf("%v：%s", err, tail(out.String(), 300))
	}
	return nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}
