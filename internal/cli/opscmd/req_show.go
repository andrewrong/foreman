package opscmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/store/migrate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// ReqShow is `foreman req <req-id>` (D-363): whether the requirement finished
// properly, read from work.db without the daemon.
func ReqShow(id string, stdout, stderr io.Writer) int {
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman req: FOREMAN_HOME is not set")
		return 1
	}
	return ReqShowAt(home, id, clock.Real().Now(), stdout, stderr)
}

func ReqShowAt(home, id string, now time.Time, stdout, stderr io.Writer) int {
	db, err := sqlite.OpenReadOnly(filepath.Join(home, "db"), migrate.Work)
	if err != nil {
		fmt.Fprintf(stderr, "foreman req: %v\n", err)
		return 1
	}
	defer db.Close()
	v, err := livetrack.Load(context.Background(), db, id)
	if err != nil {
		fmt.Fprintf(stderr, "foreman req: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, livetrack.Render(v, now, time.Local))
	return 0
}
