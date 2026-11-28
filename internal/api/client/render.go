package client

import (
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// Render is the plain-text layout of `foreman status`. Section order and
// headings are fixed; ages are relative to st.Now, and the clock line and the
// cost windows use loc.
func Render(st server.Status, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	var b strings.Builder
	fmt.Fprintf(&b, "foreman status  %s\n", st.Now.In(loc).Format("2006-01-02 15:04:05 -0700"))
	b.WriteString(daemonLine(st))
	b.WriteString("\n")

	b.WriteString("\nstartup checks\n")
	switch {
	case !st.StartupKnown:
		b.WriteString("  unavailable (daemon is not running)\n")
	case len(st.Startup) == 0:
		b.WriteString("  none\n")
	default:
		for _, l := range st.Startup {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}

	if st.DBUnavailable != "" {
		fmt.Fprintf(&b, "\ndatabase unavailable: %s\n", st.DBUnavailable)
		return b.String()
	}

	fmt.Fprintf(&b, "\nrequirements (%d active)\n", len(st.Requirements))
	for _, r := range st.Requirements {
		fmt.Fprintf(&b, "  %s  %s  %s  %s\n", r.ID, r.Priority, r.Phase, stepText(r))
		fmt.Fprintf(&b, "      %q  last run %s\n", r.Title, ago(st.Now, r.LastRun))
	}

	fmt.Fprintf(&b, "\nsessions (%d running)\n", len(st.Sessions))
	for _, s := range st.Sessions {
		m := s.Model
		if m == "" {
			m = "-"
		}
		fmt.Fprintf(&b, "  %s  %s  %s  %s  elapsed %s\n", s.RunID, s.Role, m, s.ReqID, dur(st.Now.Sub(s.StartedAt)))
	}

	fmt.Fprintf(&b, "\nwaiting on owner (%d)\n", len(st.Waiting))
	for _, w := range st.Waiting {
		line := fmt.Sprintf("  %s  %s  %s", w.Kind, w.ReqID, w.Ref)
		if w.Text != "" {
			line += fmt.Sprintf("  %q", w.Text)
		}
		if !w.Deadline.IsZero() {
			line += "  " + until(st.Now, w.Deadline)
		}
		b.WriteString(line + "\n")
	}

	b.WriteString("\ncost (USD, local time, week starts Monday)\n")
	fmt.Fprintf(&b, "  today  $%.2f  (%d runs)\n", st.Cost.TodayUSD, st.Cost.TodayRuns)
	fmt.Fprintf(&b, "  week   $%.2f  (%d runs)\n", st.Cost.WeekUSD, st.Cost.WeekRuns)
	return b.String()
}

func daemonLine(st server.Status) string {
	hb := "no heartbeat"
	if !st.HeartbeatAt.IsZero() {
		hb = "last heartbeat " + ago(st.Now, st.HeartbeatAt)
	}
	switch st.Daemon {
	case server.DaemonUp:
		return "daemon: up  " + hb
	case server.DaemonStalled:
		return "daemon: NOT RUNNING? it answers but the heartbeat is stale  " + hb
	default:
		return "daemon: DOWN (not running)  " + hb + "\nshowing what the database holds; it may be out of date"
	}
}

func stepText(r server.Req) string {
	s := "no step"
	if r.Step != "" {
		s = fmt.Sprintf("step %s %s/%s", r.Step, r.State, r.Stage)
		if r.Reason != "" {
			s += " (" + r.Reason + ")"
		}
	}
	if r.Hold != "" && r.Hold != "none" {
		s += "  hold=" + r.Hold
	}
	return s
}

func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return dur(now.Sub(t)) + " ago"
}

func until(now, t time.Time) string {
	if d := t.Sub(now); d > 0 {
		return "due in " + dur(d)
	}
	return "overdue " + dur(now.Sub(t))
}

// dur renders d with its two largest units: 45s, 3m12s, 2h05m, 1d04h.
func dur(d time.Duration) string {
	d = d.Round(time.Second)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d/time.Minute), int(d%time.Minute/time.Second))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	default:
		return fmt.Sprintf("%dd%02dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
	}
}
