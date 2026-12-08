package recover

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/modfile"
)

// literalGoVersion is a go-version that names a release (1.26 or 1.26.11), as
// opposed to an expression, stable or a range.
var literalGoVersion = regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`)

// goSetupItem is OB-20 (D-352): report-only advice on actions/setup-go steps
// whose Go toolchain or module cache is wasted. It never fails: an unreadable
// workflow or go.mod only says the advice was not checked.
func goSetupItem(ctx context.Context, t ObTarget) ObResult {
	r := ObResult{ID: "OB-20", Actor: "foremand", Status: ObPass}
	files, err := t.Workflows(ctx)
	if err != nil {
		r.Status, r.Detail = ObWarn, "无法读取 workflow 文件，setup-go 建议未检查（不阻断）："+trunc(err.Error(), 200)
		return r
	}
	mod, err := t.GoMod(ctx)
	if err != nil {
		r.Status, r.Detail = ObWarn, "无法读取 go.mod，setup-go 建议未检查（不阻断）："+trunc(err.Error(), 200)
		return r
	}
	want := goRequirement(mod)
	var advice []string
	steps := 0
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		found, adv := setupGoAdvice(n, files[n], want)
		steps += found
		advice = append(advice, adv...)
	}
	switch {
	case len(advice) > 0:
		r.Status, r.Actor = ObWarn, "owner 改 workflow（不阻断）"
		r.Detail = strings.Join(advice, "；")
	case steps == 0:
		r.Detail = "workflow 里没有 actions/setup-go 步骤，不适用"
	default:
		r.Detail = fmt.Sprintf("%d 个 actions/setup-go 步骤的 Go 版本与缓存设置正常", steps)
	}
	return r
}

// goRequirement is the Go version go.mod asks for: its toolchain line when it
// has one, else its go line ("" without go.mod or when it does not parse).
func goRequirement(mod string) string {
	f, err := modfile.Parse("go.mod", []byte(mod), nil)
	if err != nil {
		return ""
	}
	if f.Toolchain != nil && strings.HasPrefix(f.Toolchain.Name, "go") {
		return strings.TrimPrefix(f.Toolchain.Name, "go")
	}
	if f.Go != nil {
		return f.Go.Version
	}
	return ""
}

// versionCovers tells whether the literal go-version installs what go.mod
// requires: it is the same version, or a minor-only literal of the same minor.
func versionCovers(literal, want string) bool {
	return literal == want || strings.HasPrefix(want, literal+".")
}

// setupGoAdvice reads one workflow file and returns how many setup-go steps it
// has and the advice for them. A file that does not parse has none (OB-19 is
// the item that reports that).
func setupGoAdvice(file, body, want string) (steps int, advice []string) {
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string               `yaml:"uses"`
				With map[string]yaml.Node `yaml:"with"` // scalars keep their text: 1.20 stays 1.20
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if yaml.Unmarshal([]byte(body), &wf) != nil {
		return 0, nil
	}
	jobs := make([]string, 0, len(wf.Jobs))
	for j := range wf.Jobs {
		jobs = append(jobs, j)
	}
	sort.Strings(jobs)
	for _, j := range jobs {
		for i, s := range wf.Jobs[j].Steps {
			if !strings.HasPrefix(s.Uses, "actions/setup-go@") && s.Uses != "actions/setup-go" {
				continue
			}
			steps++
			where := fmt.Sprintf("%s 的 job %s 第 %d 步（actions/setup-go）", ".github/workflows/"+file, j, i+1)
			if v := s.With["go-version"].Value; literalGoVersion.MatchString(v) && want != "" && !versionCovers(v, want) {
				advice = append(advice, fmt.Sprintf("%s 固定 go-version: '%s'，与 go.mod 要求的 go%s 不一致，每次运行都会另下一份工具链且缓存 key 随之漂移；把 go-version 改为 go-version-file: go.mod", where, v, want))
			}
			if s.With["cache"].Value == "false" {
				advice = append(advice, where+"设了 cache: false，Go 模块与构建缓存被关掉；删除这一行（setup-go 默认开启缓存）")
			}
		}
	}
	return steps, advice
}
