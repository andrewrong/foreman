package services

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"strings"
)

// EnvFileEdit reports whether e is an env.X edit on a service whose env lives
// in its env_file, and which file that is (D-461).
func EnvFileEdit(home string, m map[string]*Service, e Edit) (path string, ok bool) {
	s := m[e.Service]
	if s == nil || s.EnvFile == "" || !strings.HasPrefix(e.Key, "env.") {
		return "", false
	}
	return EnvFilePath(home, s.EnvFile), true
}

// ApplyEnvFileEdit returns the env file text with e's variable set: the one line
// replaced (or appended), everything else byte for byte as it was.
func ApplyEnvFileEdit(text string, e Edit) (string, error) {
	if err := e.Validate(); err != nil {
		return "", err
	}
	name := e.bareKey()
	if !envNameRe.MatchString(name) {
		return "", fmt.Errorf("变量名 %q 不能写进环境文件", name)
	}
	line := name + "=" + e.Value
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, name+"=") {
			lines[i] = line
			return strings.Join(lines, "\n"), nil
		}
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + line + "\n", nil
}

// CheckEnvFileEdit says whether, with services.toml as it is, the env file after
// resolves to exactly the old environment of e's service plus e's variable and
// every other service and field is unchanged. file is the path of the env file.
func CheckEnvFileEdit(home, toml, file, before, after string, e Edit) error {
	load := func(text string) (map[string]*Service, error) {
		return ParseFS(home, toml, func(p string) ([]byte, error) {
			if p == file {
				return []byte(text), nil
			}
			return os.ReadFile(p)
		})
	}
	b, err := load(before)
	if err != nil {
		return err
	}
	a, err := load(after)
	if err != nil {
		return err
	}
	if len(a) != len(b) || a[e.Service] == nil || b[e.Service] == nil {
		return errors.New("编辑改动了服务集合，已放弃")
	}
	want := maps.Clone(b[e.Service].Env)
	if want == nil {
		want = map[string]string{}
	}
	want[e.bareKey()] = e.Value
	if !maps.Equal(a[e.Service].Env, want) {
		return errors.New("环境文件编辑后的环境不等于“原环境加这一项”，已放弃")
	}
	for n, x := range b {
		y := a[n]
		if n != e.Service && !maps.Equal(x.Env, y.Env) {
			return fmt.Errorf("服务 %s 的环境被改动，已放弃", n)
		}
		p, q := *x, *y
		p.Env, q.Env = nil, nil
		if !reflect.DeepEqual(p, q) {
			return fmt.Errorf("服务 %s 环境以外的内容变了，已放弃", n)
		}
	}
	return nil
}
