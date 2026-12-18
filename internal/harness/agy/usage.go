package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// UnavailableError says agy cannot report a quota on this machine for a lasting
// reason (missing, too old, API-key login): retrying soon would not help.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string { return "agy usage unavailable: " + e.Reason }

// Group is the quota of one model group: UsedPct 0..100, ResetsAt zero when the
// CLI did not say.
type Group struct {
	Name     string
	UsedPct  int64
	ResetsAt time.Time
}

// Usage asks the CLI for the per-model-group quota (D-521): `agy usage --json`,
// and `agy -p /usage --output-format json` when the first form is unknown. The
// output formats are assumed, not verified against a real CLI.
func (c Consult) Usage(ctx context.Context) ([]Group, error) {
	bin := c.Command
	if bin == "" {
		bin = Command
	}
	if _, err := exec.LookPath(bin); err != nil {
		return nil, &UnavailableError{Reason: "the agy command is not installed"}
	}
	var last error
	old := ""
	for _, args := range [][]string{{"usage", "--json"}, {"-p", "/usage", "--output-format", "json"}} {
		out, err := c.run(ctx, bin, args)
		if err == nil {
			gs, perr := ParseUsage(out)
			if perr == nil {
				return gs, nil
			}
			err = perr
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("agy: %w", ctx.Err())
		}
		if reason := unavailableReason(err.Error()); reason != "" {
			if strings.Contains(reason, "API key") {
				return nil, &UnavailableError{Reason: reason}
			}
			old = reason // the other form may still work
		}
		last = err
	}
	if old != "" {
		return nil, &UnavailableError{Reason: old}
	}
	return nil, last
}

func (c Consult) run(ctx context.Context, bin string, args []string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "foreman-agy-")
	if err != nil {
		return nil, fmt.Errorf("agy: %w", err)
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	if c.Home != "" {
		cmd.Env = append(os.Environ(), "HOME="+c.Home)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("agy %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()+stdout.String()))
	}
	return stdout.Bytes(), nil
}

// unavailableReason maps a failure text to a lasting cause, "" for anything
// that may pass (a timeout, a network error).
func unavailableReason(msg string) string {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "api key") || strings.Contains(m, "api-key") || strings.Contains(m, "apikey"):
		return "the CLI is logged in with an API key, which has no quota windows"
	case strings.Contains(m, "unknown command") || strings.Contains(m, "unrecognized") || strings.Contains(m, "unknown flag") || strings.Contains(m, "no such command"):
		return "the installed agy is too old for the usage command"
	}
	return ""
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

func normKey(k string) string { return strings.ReplaceAll(strings.ToLower(k), "_", "") }

// Slug is the window name of a group: lower case, "-" between words.
func Slug(name string) string {
	return strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

// ParseUsage reads the per-group quota from the CLI's JSON. Key spellings vary
// (camelCase, snake_case), so keys are matched ignoring case and underscores;
// the group list may be at the top level, under "usage", or inside a "response"
// string (print mode). Anything without a group list is an error: unknown is
// never a reading.
func ParseUsage(raw []byte) ([]Group, error) {
	var doc map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(raw), &doc); err != nil {
		return nil, fmt.Errorf("agy usage: output is not JSON: %w", err)
	}
	if s, ok := pick(doc, "response").(string); ok {
		var inner map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(s)), &inner) == nil {
			doc = inner
		}
	}
	for _, scope := range []map[string]any{doc, asMap(pick(doc, "usage"))} {
		for _, k := range []string{"modelgroups", "models", "groups", "quotas"} {
			if list, ok := pick(scope, k).([]any); ok {
				return groups(list)
			}
		}
	}
	return nil, errors.New("agy usage: no model group list in the output")
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func pick(m map[string]any, norm string) any {
	for k, v := range m {
		if normKey(k) == norm {
			return v
		}
	}
	return nil
}

func groups(list []any) ([]Group, error) {
	var out []Group
	for _, it := range list {
		m := asMap(it)
		name := ""
		for _, k := range []string{"name", "modelgroup", "model", "group", "id"} {
			if s, ok := pick(m, k).(string); ok && Slug(s) != "" {
				name = s
				break
			}
		}
		used, ok := usedPct(m)
		if name == "" || !ok {
			continue
		}
		g := Group{Name: Slug(name), UsedPct: int64(math.Round(math.Min(math.Max(used, 0), 100)))}
		for _, k := range []string{"resettime", "resetsat", "resetat", "reset"} {
			if t, ok := resetTime(pick(m, k)); ok {
				g.ResetsAt = t
				break
			}
		}
		out = append(out, g)
	}
	if len(out) == 0 {
		return nil, errors.New("agy usage: the group list has no readable entry")
	}
	return out, nil
}

func usedPct(m map[string]any) (float64, bool) {
	if f, ok := pick(m, "remainingfraction").(float64); ok {
		return 100 - f*100, true
	}
	for _, k := range []string{"remainingpercent", "remainingpercentage"} {
		if f, ok := pick(m, k).(float64); ok {
			return 100 - f, true
		}
	}
	for _, k := range []string{"usedpercent", "usedpercentage"} {
		if f, ok := pick(m, k).(float64); ok {
			return f, true
		}
	}
	return 0, false
}

func resetTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case string:
		p, err := time.Parse(time.RFC3339, t)
		return p, err == nil
	case float64:
		return time.Unix(int64(t), 0), t > 0
	}
	return time.Time{}, false
}
