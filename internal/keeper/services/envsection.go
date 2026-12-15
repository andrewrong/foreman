package services

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

var (
	envInlineRe = regexp.MustCompile(`^\s*env\s*=\s*\{(.*)$`)
	envDottedRe = regexp.MustCompile(`^\s*env\s*\.\s*(\S.*)$`)
	// envOtherRe is any other way a line may start the env key (quoted, or a
	// plain value): not converted, refused.
	envOtherRe = regexp.MustCompile(`^\s*["']?env["']?\s*[=.]`)
)

// hasEnvLines reports whether the service table lines[s:en] writes env as an
// inline table or dotted keys (the layouts envToSection converts).
func hasEnvLines(lines []string) bool {
	for _, l := range lines {
		if envOtherRe.MatchString(l) {
			return true
		}
	}
	return false
}

// envToSection rewrites the inline or dotted env of the service table
// lines[s:en] (s is its header) as a standalone [services.<svc>.env] section
// holding one KEY = value per line, with the edit applied. The section goes
// after the table's last non-blank line; the key, value and comment text of
// each entry is copied as written. A layout it cannot read exactly is an
// error. The result is only a candidate: ApplyEdit checks it by reparsing.
func envToSection(lines []string, s, en int, e Edit) ([]string, error) {
	var items []string
	var comment string
	kept := append([]string{}, lines[s:s+1]...)
	for _, l := range lines[s+1 : en] {
		switch m, d := envInlineRe.FindStringSubmatch(l), envDottedRe.FindStringSubmatch(l); {
		case m != nil:
			its, c, ok := splitInline(m[1])
			if !ok || items != nil {
				return nil, errors.New("该服务的内联 env 写法无法精确读取（多行或不规则），无法安全转成独立段；请自己编辑")
			}
			items, comment = its, c
		case d != nil:
			items = append(items, d[1])
		case envOtherRe.MatchString(l):
			return nil, errors.New("该服务的 env 写法无法识别，无法安全转成独立段；请自己编辑")
		default:
			kept = append(kept, l)
		}
	}
	for _, it := range items {
		if !strings.Contains(it, "=") {
			return nil, errors.New("该服务的 env 写法无法精确读取，无法安全转成独立段；请自己编辑")
		}
	}
	head := e.section()
	if comment != "" {
		head += "  " + comment
	}
	sec := append([]string{head}, items...)
	if err := replaceKey(sec, 0, len(sec), e); err != nil {
		return nil, err
	}
	// the section goes after the table's last key; comment lines right above
	// the next table belong to that table and stay below the new section
	top := len(kept)
	for en < len(lines) && top > 1 && strings.HasPrefix(strings.TrimSpace(kept[top-1]), "#") {
		top--
	}
	last := 0
	for i, l := range kept[:top] {
		if strings.TrimSpace(l) != "" {
			last = i
		}
	}
	out := append([]string{}, lines[:s]...)
	out = append(out, kept[:last+1]...)
	out = append(out, "")
	out = append(out, strings.Split(strings.Join(sec, "\n"), "\n")...)
	out = append(out, kept[last+1:]...)
	return append(out, lines[en:]...), nil
}

// skipString returns the index of the last byte of the quoted string that
// starts at s[i] (basic or literal, single or triple quoted), or -1.
func skipString(s string, i int) int {
	c := s[i]
	q := string(c)
	if strings.HasPrefix(s[i:], strings.Repeat(q, 3)) {
		q = strings.Repeat(q, 3)
	}
	for i += len(q); i < len(s) && !strings.HasPrefix(s[i:], q); i++ {
		if c == '"' && s[i] == '\\' {
			i++
		}
	}
	if i >= len(s) {
		return -1
	}
	return i + len(q) - 1
}

// splitInline reads an inline table's body (the text after its "{") into its
// top-level "key = value" items and the comment after the closing brace.
// ok is false when the table does not close on this line or is not plain.
func splitInline(s string) (items []string, comment string, ok bool) {
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\'':
			if i = skipString(s, i); i < 0 {
				return nil, "", false
			}
		case c == '#':
			return nil, "", false
		case c == '[' || c == '{':
			depth++
		case (c == ']' || c == '}') && depth > 0:
			depth--
		case (c == ',' || c == '}') && depth == 0:
			if it := strings.TrimSpace(s[start:i]); it != "" {
				items = append(items, it)
			}
			start = i + 1
			if c == '}' {
				rest := strings.TrimSpace(s[i+1:])
				return items, rest, rest == "" || strings.HasPrefix(rest, "#")
			}
		}
	}
	return nil, "", false
}

// verifyEnvEdit says whether after decodes to exactly before plus env[key] =
// value of e: nothing the rewrite touched may have changed meaning (D-460).
func verifyEnvEdit(before, after string, e Edit) error {
	var want, got map[string]any
	if _, err := toml.Decode(before, &want); err != nil {
		return err
	}
	if _, err := toml.Decode(after, &got); err != nil {
		return fmt.Errorf("改写后的 services.toml 无法解析：%w", err)
	}
	svcs, _ := want["services"].(map[string]any)
	s, _ := svcs[e.Service].(map[string]any)
	if s == nil {
		return errors.New("改写后的内容与改写前不符：服务不存在，已放弃")
	}
	env, _ := s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
		s["env"] = env
	}
	env[e.bareKey()] = e.Value
	if !reflect.DeepEqual(want, got) {
		return errors.New("env 改写后重新解析的结果不等于“原配置加这一项改动”，已放弃")
	}
	return nil
}
