package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/report/timeline"
	"github.com/andrewrong/foreman/internal/report/turns"
	"github.com/andrewrong/foreman/internal/store/migrate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const runsUsage = "usage: foreman runs waste [--since 24h] | foreman runs time <requirement id>"

// runRuns is `foreman runs waste` (D-166): where the turns of recent Runs
// went. It reads work.db and runs-ok/ and changes nothing.
func runRuns(args []string, stdout, stderr io.Writer) int {
	if len(args) == 2 && args[0] == "time" {
		return runsTime(args[1], stdout, stderr)
	}
	if len(args) == 0 || args[0] != "waste" {
		fmt.Fprintln(stderr, runsUsage)
		return 2
	}
	fs := flag.NewFlagSet("runs waste", flag.ContinueOnError)
	fs.SetOutput(stderr)
	since := fs.String("since", "24h", "window, e.g. 24h, 48h or 3d")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, runsUsage)
		return 2
	}
	window, err := parseWindow(*since)
	if err != nil {
		fmt.Fprintf(stderr, "foreman runs waste: %v\n", err)
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman runs waste: FOREMAN_HOME is not set")
		return 1
	}
	return runsWaste(context.Background(), home, clock.Real().Now(), window, *since, stdout, stderr)
}

// runsTime is `foreman runs time <req>` (D-186): where the wall time of one
// requirement went. It reads work.db and the logs and changes nothing.
func runsTime(req string, stdout, stderr io.Writer) int {
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman runs time: FOREMAN_HOME is not set")
		return 1
	}
	return runsTimeAt(home, req, clock.Real().Now(), time.Local, stdout, stderr)
}

func runsTimeAt(home, req string, now time.Time, loc *time.Location, stdout, stderr io.Writer) int {
	text, err := timeline.Text(context.Background(), home, req, now, loc)
	if err != nil {
		fmt.Fprintf(stderr, "foreman runs time: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, text)
	return 0
}

func runsWaste(ctx context.Context, home string, now time.Time, window time.Duration, label string, stdout, stderr io.Writer) int {
	db, err := sqlite.OpenReadOnly(filepath.Join(home, "db"), migrate.Work)
	if err != nil {
		fmt.Fprintf(stderr, "foreman runs waste: %v\n", err)
		return 1
	}
	defer db.Close()
	rows, skipped, err := turns.Collect(ctx, db, filepath.Join(home, "runs-ok"), now.Add(-window), now.Add(time.Second))
	if err != nil {
		fmt.Fprintf(stderr, "foreman runs waste: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, turns.Table(rows, skipped, label))
	return 0
}

// parseWindow reads "24h"-style durations and "3d" for days.
func parseWindow(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("bad --since %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("bad --since %q", s)
	}
	return d, nil
}
