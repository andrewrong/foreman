package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
)

const defaultLinesMax = 200

func linesMax(p *schema.Project) int {
	if p.Prod.LinesMax > 0 {
		return p.Prod.LinesMax
	}
	return defaultLinesMax
}

// ParseSince reads a duration back from now (2h, 30m, 1d) or an absolute time.
func ParseSince(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if days, err := strconv.Atoi(n); err == nil && days > 0 {
			return now.AddDate(0, 0, -days), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("--since %q is not a duration like 2h or a time like 2026-12-08T10:00:00Z", s)
}

var (
	// sgrRe is the colour/style escapes a coloured logger (Rust tracing) puts
	// before the stamp; they are dropped from the copy the stamp is read from.
	sgrRe    = regexp.MustCompile(`^(?:\x1b\[[0-9;]*m)+`)
	tsRe     = regexp.MustCompile(`^(\d{4})[-/](\d{2})[-/](\d{2})[T ](\d{2}:\d{2}:\d{2})(?:[.,](\d+))?(Z|[+-]\d{2}:\d{2})?`)
	kvTimeRe = regexp.MustCompile(`^time=("?)(\S+?)"?(?:\s|$)`)
)

// lineTime reads the timestamp a log line starts with (after any leading ANSI
// colour codes): a bare stamp (Python
// logging, Go std log, RFC3339), a leading time= key (slog text handler) or a
// "time"/"ts" field of a JSON object line (slog JSON). A zone-less stamp is
// read in zone.
func lineTime(line string, zone *time.Location) (time.Time, bool) {
	line = sgrRe.ReplaceAllString(line, "")
	switch {
	case strings.HasPrefix(line, "{"):
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &obj) != nil {
			return time.Time{}, false
		}
		for _, k := range [...]string{"time", "ts"} {
			var s string
			if json.Unmarshal(obj[k], &s) == nil {
				return stampTime(s, zone)
			}
		}
		return time.Time{}, false
	case strings.HasPrefix(line, "time="):
		if m := kvTimeRe.FindStringSubmatch(line); m != nil {
			return stampTime(m[2], zone)
		}
		return time.Time{}, false
	}
	return stampTime(line, zone)
}

// stampTime parses the leading timestamp of s.
func stampTime(s string, zone *time.Location) (time.Time, bool) {
	m := tsRe.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	frac := ""
	if m[5] != "" {
		frac = "." + m[5]
	}
	v := m[1] + "-" + m[2] + "-" + m[3] + "T" + m[4] + frac
	if m[6] == "" {
		t, err := time.ParseInLocation(time.RFC3339Nano, v+"Z", time.UTC)
		if err != nil {
			return time.Time{}, false
		}
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), zone), true
	}
	t, err := time.Parse(time.RFC3339Nano, v+m[6])
	return t, err == nil
}

// logFilter keeps the lines at or after since that match re; a line with no
// timestamp follows the decision made for the line above it.
type logFilter struct {
	since   time.Time
	re      *regexp.Regexp
	include bool
	seenTS  bool
	zone    *time.Location
}

func (f *logFilter) keep(line string) bool {
	if !f.since.IsZero() {
		if t, ok := lineTime(line, f.zone); ok {
			f.seenTS = true
			f.include = !t.Before(f.since)
		}
		if !f.include {
			return false
		}
	}
	return f.re == nil || f.re.MatchString(line)
}

// logTarget finds where a service's log is: the project toml's log_path or
// container wins; a service it does not declare that way is looked up in
// keeper's services.toml (D-473); any other name is refused.
func (b *Broker) logTarget(ctx context.Context, p *schema.Project, r Request) (path, container string, err error) {
	if r.Target == "" {
		return "", "", &Denied{"unknown-service", "not a declared service: "}
	}
	for _, s := range p.Services {
		if s.Name == r.Target {
			path, container = s.LogPath, s.Container
		}
	}
	if path != "" || container != "" {
		return path, container, nil
	}
	if b.Keeper != nil {
		for _, k := range b.Keeper(r.Project) {
			switch {
			case k.Name != r.Target:
			case k.Docker:
				container, err = b.composeContainer(ctx, k.Name)
				return "", container, err
			default:
				return k.Path, "", nil
			}
		}
	}
	return "", "", &Denied{"unknown-service", "not a declared service: " + r.Target}
}

// log returns the newest filtered lines of a service's log (PR-7).
func (b *Broker) log(ctx context.Context, p *schema.Project, r Request) (outcome, error) {
	path, container, err := b.logTarget(ctx, p, r)
	if err != nil {
		return outcome{}, err
	}
	f := &logFilter{zone: b.Zone}
	if f.zone == nil {
		f.zone = time.Local
	}
	if f.since, err = ParseSince(r.Since, b.Clock.Now()); err != nil {
		return outcome{}, err
	}
	if r.Grep != "" {
		if f.re, err = regexp.Compile(r.Grep); err != nil {
			return outcome{}, fmt.Errorf("--grep: %w", err)
		}
	}
	max := linesMax(p)
	bound, capped := max, true
	if r.Tail > 0 && r.Tail < max {
		bound, capped = r.Tail, false
	}
	var lines []string
	var dropped bool
	if container != "" {
		lines, dropped, err = b.dockerLog(ctx, container, f, f.re != nil, capped, bound)
	} else {
		lines, dropped, err = scanLog(path, f, bound)
	}
	if err != nil {
		return outcome{}, err
	}
	out := outcome{access: "-", rows: len(lines), trunc: capped && dropped, digest: fmt.Sprintf("since=%s grep=%s tail=%d", r.Since, r.Grep, r.Tail)}
	out.text = strings.Join(lines, "\n")
	if out.trunc {
		out.text += fmt.Sprintf("\n... truncated: only the newest %d lines are shown", max)
	}
	return out, nil
}

// scanLog streams the file and keeps the last bound lines the filter accepts.
func scanLog(path string, f *logFilter, bound int) (kept []string, dropped bool, err error) {
	fh, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, fmt.Errorf("the log file cannot be read: %w", fs.ErrNotExist)
	}
	if err != nil {
		return nil, false, errors.New("the log file cannot be read")
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		if !f.keep(sc.Text()) {
			continue
		}
		kept = append(kept, sc.Text())
		if len(kept) > 2*bound {
			dropped = true
			kept = append(kept[:0], kept[len(kept)-bound:]...)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, false, errors.New("the log file cannot be read")
	}
	if !f.since.IsZero() && !f.seenTS {
		return nil, false, errors.New("--since needs timestamps but no line of the log starts with one")
	}
	if len(kept) > bound {
		dropped = true
		kept = kept[len(kept)-bound:]
	}
	return kept, dropped, nil
}

// ReadLog is the newest tail lines of the log file at path logged at or after
// since (zero: all), for the owner's `foreman logs` (D-478).
func ReadLog(path string, since time.Time, tail int) ([]string, error) {
	lines, _, err := scanLog(path, &logFilter{since: since, zone: time.Local}, tail)
	return lines, err
}
