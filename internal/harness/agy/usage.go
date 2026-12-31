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

// Reading is one quota bucket of a model group: Window is "5h" or "7d", UsedPct
// 0..100, ResetsAt zero when the CLI did not say.
type Reading struct {
	Group    string // slug of the group name, e.g. "claude-and-gpt-models"
	Window   string
	UsedPct  int64
	ResetsAt time.Time
}

// Usage asks the CLI for the per-model-group quota (D-521): `agy usage --json`
// (format verified against agy 1.5.32), and `agy -p /usage --output-format
// json` when the first form is unknown (not verified).
func (c Consult) Usage(ctx context.Context) ([]Reading, error) {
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
	// Never c.Home: that is the sandboxed consult's, and outside the sandbox a
	// CLI started there asks for a keychain it does not have (D-711).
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

// Slug is the group's name as a resource-name part: lower case, "-" between words.
func Slug(name string) string {
	return strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

type usageDoc struct {
	Command struct {
		Data struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					Window            string   `json:"window"`
					Disabled          bool     `json:"disabled"`
					RemainingFraction *float64 `json:"remaining_fraction"`
					ResetTime         string   `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// ParseUsage reads the quota buckets from `agy usage --json` (.command.data.
// groups[].buckets[]); the tab-separated "response" text is ignored. The
// fraction is the REMAINING share. A disabled bucket, one without a fraction
// and one of an unknown window carry no reading: unknown is never 0% used.
// Output without a group list is an error.
func ParseUsage(raw []byte) ([]Reading, error) {
	var doc usageDoc
	if err := json.Unmarshal(bytes.TrimSpace(raw), &doc); err != nil {
		return nil, fmt.Errorf("agy usage: output is not JSON: %w", err)
	}
	groups := doc.Command.Data.Groups
	if len(groups) == 0 {
		return nil, errors.New("agy usage: no model group list in the output")
	}
	var out []Reading
	for _, g := range groups {
		slug := Slug(g.Name)
		for _, b := range g.Buckets {
			win := map[string]string{"5h": "5h", "weekly": "7d"}[b.Window]
			if slug == "" || win == "" || b.Disabled || b.RemainingFraction == nil {
				continue
			}
			r := Reading{Group: slug, Window: win, UsedPct: int64(math.Round((1 - math.Min(math.Max(*b.RemainingFraction, 0), 1)) * 100))}
			if t, err := time.Parse(time.RFC3339, b.ResetTime); err == nil {
				r.ResetsAt = t
			}
			out = append(out, r)
		}
	}
	return out, nil
}
