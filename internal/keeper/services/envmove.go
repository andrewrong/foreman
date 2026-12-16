package services

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The two directions of an env move (D-461).
const (
	MoveSplit = "split" // inline env -> env_file
	MoveJoin  = "join"  // env_file -> section [services.<name>.env]
)

// EnvMove is a planned move of one service's env between services.toml and its
// env file: the new services.toml, and for a split the file to create. Plans are
// only returned when the resolved environment of every service is identical
// before and after (D-461).
type EnvMove struct {
	Toml     string
	File     string   // env_file as written in services.toml
	FileText string   // the env file to create (split only)
	Keys     []string // the variable names, sorted; never the values
}

var envFileLineRe = regexp.MustCompile(`^\s*env_file\s*=`)

// PlanEnvMove plans move for service svc of the services.toml text. read is the
// file system (env files). It refuses anything that would change what any
// service resolves to, or that is not a plain move.
func PlanEnvMove(home, text, move, svc string, read func(string) ([]byte, error)) (EnvMove, error) {
	before, err := ParseFS(home, text, read)
	if err != nil {
		return EnvMove{}, err
	}
	s := before[svc]
	if s == nil {
		return EnvMove{}, fmt.Errorf("没有声明的服务 %s", svc)
	}
	p := EnvMove{Keys: slices.Sorted(maps.Keys(s.Env))}
	lines := strings.Split(text, "\n")
	var out []string
	wantFile := ""
	switch move {
	case MoveSplit:
		if len(s.Env) == 0 || s.EnvFile != "" {
			return EnvMove{}, fmt.Errorf("服务 %s 没有写在 services.toml 里的 env，无需搬出", svc)
		}
		p.File = "env/" + svc + ".env"
		if _, err := read(EnvFilePath(home, p.File)); !errors.Is(err, fs.ErrNotExist) {
			return EnvMove{}, fmt.Errorf("目标环境文件 %s 已存在或无法确认不存在，不覆盖", p.File)
		}
		if p.FileText, err = RenderEnvFile(s.Env); err != nil {
			return EnvMove{}, err
		}
		out, err = splitEnvLines(lines, svc, p.File)
		wantFile = p.File
	case MoveJoin:
		if s.EnvFile == "" {
			return EnvMove{}, fmt.Errorf("服务 %s 没有使用 env_file，无需搬回", svc)
		}
		p.File = s.EnvFile
		out, err = joinEnvLines(lines, svc, s.Env)
	default:
		return EnvMove{}, fmt.Errorf("未知的搬移方向 %q", move)
	}
	if err != nil {
		return EnvMove{}, err
	}
	p.Toml = strings.Join(out, "\n")
	readAfter := func(path string) ([]byte, error) {
		if move == MoveSplit && path == EnvFilePath(home, p.File) {
			return []byte(p.FileText), nil
		}
		return read(path)
	}
	after, err := ParseFS(home, p.Toml, readAfter)
	if err != nil {
		return EnvMove{}, fmt.Errorf("搬移后的 services.toml 无法解析：%w", err)
	}
	if after[svc] == nil || after[svc].EnvFile != wantFile {
		return EnvMove{}, errors.New("搬移后 env_file 不是预期的值，已放弃")
	}
	if err := sameServices(before, after, ""); err != nil {
		return EnvMove{}, err
	}
	return p, nil
}

// sameServices says whether after is before with nothing changed but how each
// env is stored (an env move: every Env byte for byte, only svc's EnvFile may
// differ, the caller checks it): the same services, the same Env for every one except
// changedEnv (whose Env the caller judges), and every other field equal.
func sameServices(before, after map[string]*Service, changedEnv string) error {
	if len(before) != len(after) {
		return errors.New("服务集合不一致，已放弃")
	}
	for n, b := range before {
		a := after[n]
		if a == nil {
			return fmt.Errorf("服务 %s 不见了，已放弃", n)
		}
		if n != changedEnv && !maps.Equal(a.Env, b.Env) {
			return fmt.Errorf("服务 %s 的环境与现在不一致，已放弃", n)
		}
		x, y := *a, *b
		x.Env, y.Env, x.EnvFile, y.EnvFile = nil, nil, "", ""
		if !reflect.DeepEqual(x, y) {
			return fmt.Errorf("服务 %s 环境以外的内容变了，已放弃", n)
		}
	}
	return nil
}

// splitEnvLines drops the service's inline, dotted or section env and adds
// env_file right under its header. Comments inside the removed env text are not
// carried (only the environment is guaranteed); the reparse in PlanEnvMove is
// the guard for everything else.
func splitEnvLines(lines []string, svc, file string) ([]string, error) {
	s, en := findSection(lines, "[services."+svc+"]")
	if s < 0 {
		return nil, fmt.Errorf("services.toml 里没有写成 [services.%s] 的服务段", svc)
	}
	out := append([]string{}, lines[:s+1]...)
	out = append(out, "env_file = "+strconv.Quote(file))
	for _, l := range lines[s+1 : en] {
		m := envInlineRe.FindStringSubmatch(l)
		if m != nil {
			if _, _, ok := splitInline(m[1]); !ok {
				return nil, errors.New("该服务的内联 env 写法无法精确读取（多行或不规则），请自己编辑")
			}
			continue
		}
		if envDottedRe.MatchString(l) {
			continue
		}
		if envOtherRe.MatchString(l) {
			return nil, errors.New("该服务的 env 写法无法识别，请自己编辑")
		}
		out = append(out, l)
	}
	out = append(out, lines[en:]...)
	if st, end := findSection(out, "[services."+svc+".env]"); st >= 0 {
		for end > st+1 && (strings.TrimSpace(out[end-1]) == "" || strings.HasPrefix(strings.TrimSpace(out[end-1]), "#")) {
			end-- // blank and comment lines above the next table stay with it
		}
		out = slices.Delete(out, st, end)
	}
	return out, nil
}

// joinEnvLines drops the service's env_file line and adds a section with env
// after the last key of its table.
func joinEnvLines(lines []string, svc string, env map[string]string) ([]string, error) {
	s, en := findSection(lines, "[services."+svc+"]")
	if s < 0 {
		return nil, fmt.Errorf("services.toml 里没有写成 [services.%s] 的服务段", svc)
	}
	var kept []string
	for _, l := range lines[s+1 : en] {
		if !envFileLineRe.MatchString(l) {
			kept = append(kept, l)
		}
	}
	if len(kept) != en-s-2 {
		return nil, errors.New("services.toml 里找不到唯一的 env_file 行，请自己编辑")
	}
	top := len(kept)
	for top > 0 && (strings.TrimSpace(kept[top-1]) == "" || strings.HasPrefix(strings.TrimSpace(kept[top-1]), "#")) {
		top--
	}
	sec := []string{"", "[services." + svc + ".env]"}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		sec = append(sec, k+" = "+tomlString(env[k]))
	}
	out := append([]string{}, lines[:s+1]...)
	out = append(out, kept[:top]...)
	out = append(out, sec...)
	out = append(out, kept[top:]...)
	return append(out, lines[en:]...), nil
}

// tomlString is v as a TOML basic string: only backslash, quote and control
// characters are escaped, everything else is written as is.
func tomlString(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
