package services

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/BurntSushi/toml"
)

// MaxBlock bounds a proposed new-service block.
const MaxBlock = 16 << 10

// validateBlock is Edit.Validate for a new-service proposal (D-467): the block
// is only the [services.<name>] table (and its env section), the name is free
// of other keys, and no env entry looks like a secret. Whether the block is a
// valid service is judged by Parse in CheckEdit, with every other service.
func (e Edit) validateBlock() error {
	if e.Key != "" || e.Value != "" {
		return errors.New("新增服务的提议不带键和值，只带服务段")
	}
	if len(e.Block) > MaxBlock || strings.ContainsRune(e.Block, 0) {
		return errors.New("服务段过长或含 NUL")
	}
	svc, err := decodeBlock(e)
	if err != nil {
		return err
	}
	env, _ := svc["env"].(map[string]any)
	for k, v := range env {
		if secretKeyRe.MatchString(k) {
			return fmt.Errorf("env 变量 %s 的名字像密钥，不允许由 AI 提议；请自己编辑", k)
		}
		if s, ok := v.(string); ok && secretValueRe.MatchString(s) {
			return fmt.Errorf("env 值 %q 像是引用密钥或凭据，不允许由 AI 提议；请自己编辑", s)
		}
	}
	return nil
}

// decodeBlock is the service table of the block; it refuses a block that holds
// anything but the table [services.<Service>] (and its sub-tables), or that
// does not start with that header, which is what makes an append a new table.
func decodeBlock(e Edit) (map[string]any, error) {
	head := "[services." + e.Service + "]"
	first := ""
	for _, l := range strings.Split(e.Block, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			first = normLine(l)
			break
		}
	}
	if first != head && !strings.HasPrefix(first, head+"#") {
		return nil, fmt.Errorf("服务段必须以 %s 开头", head)
	}
	var m map[string]any
	if _, err := toml.Decode(e.Block, &m); err != nil {
		return nil, fmt.Errorf("服务段不是合法的 TOML：%w", err)
	}
	svcs, _ := m["services"].(map[string]any)
	svc, _ := svcs[e.Service].(map[string]any)
	if len(m) != 1 || len(svcs) != 1 || svc == nil {
		return nil, fmt.Errorf("服务段只能含 %s 这一个表（可带它的 env 段），不能碰其他表", head)
	}
	return svc, nil
}

func hasService(text, name string) (map[string]any, error) {
	var m map[string]any
	if _, err := toml.Decode(text, &m); err != nil {
		return nil, err
	}
	svcs, _ := m["services"].(map[string]any)
	if _, ok := svcs[name]; ok {
		return nil, fmt.Errorf("服务 %s 已经声明", name)
	}
	return m, nil
}

// appendService is ApplyEdit for a new service: the block verbatim at the end.
func appendService(text string, e Edit) (string, error) {
	if _, err := hasService(text, e.Service); err != nil {
		return "", err
	}
	out := strings.TrimRight(text, "\n")
	if out != "" {
		out += "\n\n"
	}
	return out + strings.TrimSpace(e.Block) + "\n", nil
}

// checkNewService is CheckEdit for a new service: after is valid and decodes to
// exactly before plus this service (verifyEnvEdit's rule, D-460).
func checkNewService(home, before, after string, e Edit) error {
	if _, err := Parse(home, after); err != nil {
		return err
	}
	want, err := hasService(before, e.Service)
	if err != nil {
		return err
	}
	svc, err := decodeBlock(e)
	if err != nil {
		return err
	}
	if want == nil {
		want = map[string]any{}
	}
	svcs, _ := want["services"].(map[string]any)
	if svcs == nil {
		svcs = map[string]any{}
	}
	svcs[e.Service] = svc
	want["services"] = svcs
	var got map[string]any
	if _, err := toml.Decode(after, &got); err != nil {
		return err
	}
	if !reflect.DeepEqual(want, got) {
		return errors.New("追加后的配置不等于原配置加这一个服务，已放弃")
	}
	return nil
}
