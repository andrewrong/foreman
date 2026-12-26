package services

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Edit is an AI-proposed change of one non-secret scalar of one service in
// services.toml (D-377). It only describes the change; the owner's tap and the
// keeper apply it.
type Edit struct {
	Service  string `json:"service"`
	Key      string `json:"key"`   // a key of editKinds, or env.<NAME>
	Value    string `json:"value"` // plain text; Literal makes the TOML literal
	Reason   string `json:"reason"`
	Proposer string `json:"proposer"`
	// Block is the whole [services.<Service>] table (and its env section) of a
	// NEW service to append to services.toml (D-467); Key and Value are empty then.
	Block string `json:"block,omitempty"`
	// Move is "split" or "join" (D-461): move the service's env between
	// services.toml and its env file with the resolved env unchanged; Key, Value
	// and Block are empty then.
	Move string `json:"move,omitempty"`
}

// editKinds are the scalar keys an edit may change. Argv keys (run, build,
// migrate, ...), repo, way, dir and the path lists are not here: they decide
// what the keeper executes, which only the owner edits by hand.
func editKinds() map[string]string {
	return map[string]string{
		"health": "string", "deploy": "string", "deploy_window": "string", "deploy_window_weekend": "string", "deploy_zone": "string",
		"restart_unhealthy": "string", "settle_wait": "string", "settle_every": "string",
		"stop_grace": "string", "busy_max": "string",
		"settle_ok": "int", "keep": "int",
		"boot": "bool", "settle_ignore_health": "bool",
	}
}

var (
	envNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	secretKeyRe = regexp.MustCompile(`(?i)TOKEN|SECRET|KEY|PASSWORD|PASSWD|CREDENTIAL|PRIVATE|AUTH|^KEEPER_|^CREW_`)
	// An env value that names a secret, a credential or an env file is refused.
	secretValueRe = regexp.MustCompile(`(?i)secret|credential|keeper_|\.env\b|\.pem\b|id_rsa|\.ssh|token`)
)

// MaxEditValue bounds a proposed value.
const MaxEditValue = 512

func (e Edit) kind() (string, error) {
	if name, ok := strings.CutPrefix(e.Key, "env."); ok {
		if !envNameRe.MatchString(name) {
			return "", fmt.Errorf("env 变量名 %q 不合法", name)
		}
		if secretKeyRe.MatchString(name) {
			return "", fmt.Errorf("env 变量 %s 的名字像密钥（TOKEN/SECRET/KEY/PASSWORD/CREDENTIAL 等），不允许由 AI 提议；请自己编辑", name)
		}
		return "string", nil
	}
	k, ok := editKinds()[e.Key]
	if !ok {
		return "", fmt.Errorf("键 %q 不在可提议修改的范围内（只允许 env.<NAME> 与 %s）", e.Key, editKeyList())
	}
	return k, nil
}

func editKeyList() string {
	var ks []string
	for k := range editKinds() {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return strings.Join(ks, "、")
}

// Validate refuses an edit that is not allowed or not well formed; it does not
// look at the file. When in doubt it refuses (D-377).
func (e Edit) Validate() error {
	if !nameRe.MatchString(e.Service) {
		return fmt.Errorf("服务名 %q 不合法", e.Service)
	}
	if strings.TrimSpace(e.Reason) == "" {
		return errors.New("提议必须写明理由")
	}
	if len(e.Value) > MaxEditValue || strings.ContainsAny(e.Value, "\r\n\x00") {
		return errors.New("值过长或含换行")
	}
	if e.Move != "" {
		if (e.Move != MoveSplit && e.Move != MoveJoin) || e.Key != "" || e.Value != "" || e.Block != "" {
			return fmt.Errorf("搬移提议只能是 %s 或 %s，且不带键、值或服务段", MoveSplit, MoveJoin)
		}
		return nil
	}
	if e.Block != "" {
		return e.validateBlock()
	}
	kind, err := e.kind()
	if err != nil {
		return err
	}
	switch kind {
	case "int":
		if n, err := strconv.Atoi(e.Value); err != nil || n < 0 {
			return fmt.Errorf("%s 需要非负整数，得到 %q", e.Key, e.Value)
		}
	case "bool":
		if e.Value != "true" && e.Value != "false" {
			return fmt.Errorf("%s 需要 true 或 false，得到 %q", e.Key, e.Value)
		}
	default:
		if strings.HasPrefix(e.Key, "env.") && secretValueRe.MatchString(e.Value) {
			return fmt.Errorf("env 值 %q 像是引用密钥或凭据，不允许由 AI 提议；请自己编辑", e.Value)
		}
	}
	return nil
}

// Literal is Value as a TOML literal.
func (e Edit) Literal() string {
	if k, _ := e.kind(); k == "string" {
		return strconv.Quote(e.Value)
	}
	return e.Value
}

func (e Edit) section() string {
	if strings.HasPrefix(e.Key, "env.") {
		return "[services." + e.Service + ".env]"
	}
	return "[services." + e.Service + "]"
}

func (e Edit) bareKey() string { return strings.TrimPrefix(e.Key, "env.") }

var scalarLineRe = regexp.MustCompile(`^("([^"\\]|\\.)*"|'[^']*'|-?[0-9]+|true|false)\s*(#.*)?$`)

// ApplyEdit returns text with the edit made, changing only that one line (or
// adding it). Comments and layout stay. A layout it cannot edit safely (the
// key is an inline table or multi-line value, the service is missing) is an
// error: the owner edits that by hand.
func ApplyEdit(text string, e Edit) (string, error) {
	if err := e.Validate(); err != nil {
		return "", err
	}
	if e.Block != "" {
		return appendService(text, e)
	}
	lines := strings.Split(text, "\n")
	svcHead := "[services." + e.Service + "]"
	if s, _ := findSection(lines, svcHead); s < 0 {
		return "", fmt.Errorf("services.toml 里没有写成 %s 的服务段", svcHead)
	}
	start, end := findSection(lines, e.section())
	if start < 0 { // env table not there yet
		s, en := findSection(lines, svcHead)
		if hasEnvLines(lines[s+1 : en]) { // inline or dotted env: make it a section (D-460)
			out, err := envToSection(lines, s, en, e)
			if err != nil {
				return "", err
			}
			after := strings.Join(out, "\n")
			if err := verifyEnvEdit(text, after, e); err != nil {
				return "", err
			}
			return after, nil
		}
		return strings.TrimRight(text, "\n") + "\n\n" + e.section() + "\n" + e.bareKey() + " = " + e.Literal() + "\n", nil
	}
	if err := replaceKey(lines, start, end, e); err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

func normLine(l string) string { return strings.Join(strings.Fields(l), "") }

// findSection is the line range [start, end) of the table headed h; start is
// -1 when there is none.
func findSection(lines []string, h string) (start, end int) {
	start = -1
	for i, l := range lines {
		if start < 0 {
			if n := normLine(l); n == h || strings.HasPrefix(n, h+"#") {
				start = i
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(l), "[") {
			return start, i
		}
	}
	return start, len(lines)
}

// replaceKey rewrites the key's line inside lines[start:end] in place, or adds
// it after the section's last non-blank line.
func replaceKey(lines []string, start, end int, e Edit) error {
	keyRe := regexp.MustCompile(`^(\s*)` + regexp.QuoteMeta(e.bareKey()) + `\s*=\s*(.*)$`)
	last := start
	for i := start + 1; i < end; i++ {
		if strings.TrimSpace(lines[i]) != "" {
			last = i
		}
		m := keyRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		sm := scalarLineRe.FindStringSubmatch(m[2])
		if sm == nil {
			return fmt.Errorf("键 %s 现在的写法不是单行标量，无法安全编辑；请自己编辑", e.Key)
		}
		lines[i] = m[1] + e.bareKey() + " = " + e.Literal()
		if sm[3] != "" {
			lines[i] += " " + sm[3]
		}
		return nil
	}
	// The caller joins lines with newlines: the new line rides on `last`.
	lines[last] += "\n" + e.bareKey() + " = " + e.Literal()
	return nil
}

// CheckEdit says whether after is before with only the edit's key changed, and
// whether after is a valid services.toml (home is for Parse's defaults). It is
// the guard behind ApplyEdit: whatever the text edit did, nothing else moved.
func CheckEdit(home, before, after string, e Edit) error {
	if e.Block != "" {
		return checkNewService(home, before, after, e)
	}
	if _, err := Parse(home, after); err != nil {
		return err
	}
	var a, b map[string]any
	if _, err := toml.Decode(before, &a); err != nil {
		return err
	}
	if _, err := toml.Decode(after, &b); err != nil {
		return err
	}
	drop := func(m map[string]any) {
		svcs, _ := m["services"].(map[string]any)
		s, _ := svcs[e.Service].(map[string]any)
		if s == nil {
			return
		}
		if strings.HasPrefix(e.Key, "env.") {
			if env, ok := s["env"].(map[string]any); ok {
				delete(env, e.bareKey())
				if len(env) == 0 {
					delete(s, "env")
				}
			}
			return
		}
		delete(s, e.Key)
	}
	drop(a)
	drop(b)
	if !reflect.DeepEqual(a, b) {
		return errors.New("编辑改动了目标键以外的内容，已放弃")
	}
	return nil
}
