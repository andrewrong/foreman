package rehearse

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// ScratchBuild runs a keeper service's build line in a scratch checkout of
// the base branch and checks that every declared artifact exists. Nothing is
// deployed, started or written outside the scratch directory.
func ScratchBuild(ctx context.Context, acc Acc, sources []string, branch string, s *services.Service) Step {
	st := Step{Stage: StageKeeper, Name: s.Name + " 构建产物", Class: ClassProject}
	acc = acc.Filled()
	dir, cleanup, err := acc.Checkout(ctx, sources, branch)
	if err != nil {
		st.Detail, st.Class = err.Error(), ClassForeman
		return st
	}
	defer cleanup()
	env, prefix, _, err := acc.Tools(dir)
	if err != nil {
		st.Detail, st.Class = err.Error(), ClassForeman
		return st
	}
	if len(s.Build) > 0 {
		// The same argv keeper's deploy runs (services.BuildArgv), not a
		// shell line per element.
		argv, err := s.BuildArgv(prefix)
		if err != nil {
			st.Detail = err.Error()
			return st
		}
		out, exit, err := acc.Exec(ctx, dir, env, argv)
		if err != nil || exit != 0 {
			if len(out) > 600 {
				out = out[len(out)-600:]
			}
			if err != nil {
				st.Class = ClassForeman // the command could not be started
			}
			st.Detail = fmt.Sprintf("构建命令失败：%s\n(exit %d, %v)\n%s", strings.Join(argv, " "), exit, err, out)
			return st
		}
	}
	var missing []string
	for _, a := range s.Artifacts {
		if _, err := os.Stat(filepath.Join(dir, a)); err != nil {
			missing = append(missing, a)
		}
	}
	if len(missing) > 0 {
		st.Detail = "构建后缺少产物：" + strings.Join(missing, "、")
		return st
	}
	st.OK = true
	return st
}

// StaticChecks are the checks that need no running service: a docker
// service's compose file exists and takes the keeper image, and the health
// port is not shared with another declared service.
func StaticChecks(dir string, s *services.Service, all map[string]*services.Service) []Step {
	var out []Step
	add := func(name string, ok bool, detail string) {
		out = append(out, Step{Stage: StageKeeper, Name: s.Name + " " + name, OK: ok, Detail: detail, Class: ClassProject})
	}
	if s.Way == "docker" {
		compose := s.Compose
		if compose == "" {
			compose = services.DefaultCompose
		}
		body, err := os.ReadFile(filepath.Join(dir, compose))
		switch {
		case err != nil:
			add("image", false, "compose 文件不存在："+compose)
		case !strings.Contains(string(body), "KEEPER_IMAGE") && !strings.Contains(string(body), "CREW_IMAGE"):
			add("image", false, "compose 文件的 image 没有使用 keeper 注入的镜像变量（KEEPER_IMAGE），镜像名与 keeper 不一致")
		default:
			add("image", true, "")
		}
	}
	if s.Health != "" {
		port := healthPort(s.Health)
		var clash []string
		for n, o := range all {
			if n != s.Name && o.Health != "" && healthPort(o.Health) == port {
				clash = append(clash, n)
			}
		}
		sort.Strings(clash)
		if len(clash) > 0 {
			add("health", false, fmt.Sprintf("health 端口 %s 与 %s 重复", port, strings.Join(clash, "、")))
		} else {
			add("health", true, "")
		}
	}
	return out
}

func healthPort(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if p := u.Port(); p != "" {
		return p
	}
	return "80"
}
