// Package toolchain keeps a keeper build's tool versions to one source: the
// repository's mise.toml (D-417). The build runs under `mise exec --` with an
// environment that carries no toolchain variable of the keeper's own.
package toolchain

import (
	"errors"
	"fmt"
	"go/version"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/mod/modfile"
)

// Env is environ as a build may see it: no GOROOT, GOBIN, GOTOOLCHAIN or
// mise variable (MISE_*, __MISE_*) of the keeper's own, and GOTOOLCHAIN=local so
// that Go never downloads or switches a toolchain.
func Env(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GOROOT" || k == "GOBIN" || k == "GOTOOLCHAIN" || strings.HasPrefix(k, "MISE_") || strings.HasPrefix(k, "__MISE_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GOTOOLCHAIN=local")
}

var versionRe = regexp.MustCompile(`^\d+\.\d+(\.\d+)?((rc|beta)\d+)?$`)

// Preflight checks the build workspace dir before its build: mise.toml must be
// there, and the go it declares must not be older than go.mod's go directive.
// A go.mod toolchain line that differs from mise.toml's go is only a warning.
func Preflight(dir string) (warn string, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "mise.toml"))
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("仓库根目录没有 mise.toml：host 服务的构建工具版本只来自它。请在仓库里添加 mise.toml，声明构建需要的工具（例如 go、bun）")
	}
	if err != nil {
		return "", err
	}
	tools, err := Declared(string(raw))
	if err != nil {
		return "", fmt.Errorf("mise.toml 无法解析：%w", err)
	}
	want := tools["go"]
	if !versionRe.MatchString(want) {
		return "", nil // not declared, or latest/lts/a ref: nothing to compare
	}
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", nil
	}
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil || f.Go == nil {
		return "", nil // `go build` reports a broken go.mod itself
	}
	if tooOld(want, f.Go.Version) {
		return "", fmt.Errorf("mise.toml 的 go %s 低于 go.mod 的 go %s：请把 mise.toml 的 go 升到不低于 %s", want, f.Go.Version, f.Go.Version)
	}
	if f.Toolchain != nil {
		if tc := strings.TrimPrefix(f.Toolchain.Name, "go"); strings.HasPrefix(f.Toolchain.Name, "go") && tc != want && !strings.HasPrefix(tc, want+".") {
			warn = fmt.Sprintf("go.mod 的 toolchain %s 与 mise.toml 的 go %s 不一致，构建用 mise.toml 的版本", f.Toolchain.Name, want)
		}
	}
	return warn, nil
}

// goVersion is the version string of a mise tools entry: "1.26.10", an array
// of them (the first counts) or a table with a version key.
func goVersion(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		if len(x) > 0 {
			return goVersion(x[0])
		}
	case map[string]any:
		return goVersion(x["version"])
	}
	return ""
}

// tooOld reports whether mise's go (a full version, or a "1.27" prefix that
// mise resolves to the newest patch) cannot satisfy the go.mod directive.
func tooOld(mise, gomod string) bool {
	if strings.Count(mise, ".") < 2 && !strings.ContainsAny(mise, "rb") {
		return version.Compare(version.Lang("go"+mise), version.Lang("go"+gomod)) < 0
	}
	return version.Compare("go"+mise, "go"+gomod) < 0
}

// Declared is the tools table of a mise.toml: the version each tool is written
// with ("" when it carries none), keyed by the tool's name as written and, for
// a backend name such as "npm:pnpm", also by its last element ("pnpm").
func Declared(content string) (map[string]string, error) {
	var m struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(content, &m); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(m.Tools))
	for name, v := range m.Tools {
		ver := goVersion(v)
		out[name] = ver
		if i := strings.LastIndexAny(name, ":/"); i >= 0 {
			if _, dup := m.Tools[name[i+1:]]; !dup {
				out[name[i+1:]] = ver
			}
		}
	}
	return out, nil
}
