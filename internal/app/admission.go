package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/migrate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// AdmissionLines is the D-323 surface of `foreman config check`: S1 (offline
// build and test) and S2 (sandbox test hygiene) of every served project, read
// from the project's mirror and its last health record. It runs no L0 and
// writes nothing; what cannot be read is shown as unknown, never as a pass.
func AdmissionLines(ctx context.Context, home string, eff *schema.Effective) []string {
	profiles, perr := schema.LoadEmbedded()
	var names []string
	for n, p := range eff.Projects {
		if !p.TrackingOnly {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var db *sqlite.DB
	if d, err := sqlite.OpenReadOnly(filepath.Join(home, "db"), migrate.Global); err == nil {
		db = d
		defer db.Close()
	}
	var out []string
	for _, n := range names {
		unknown := func(why string) {
			out = append(out, fmt.Sprintf("%s S1 unknown: %s", n, why), fmt.Sprintf("%s S2 unknown: %s", n, why))
		}
		dir := session.MirrorDir(home, n)
		if _, err := os.Stat(dir); err != nil {
			unknown("no mirror yet")
			continue
		}
		if perr != nil {
			unknown(perr.Error())
			continue
		}
		g, err := wsgit.New(wsgit.Config{Home: filepath.Join(home, "githome")})
		if err != nil {
			unknown(err.Error())
			continue
		}
		pr := recover.LangProbe{
			Tree: session.OpenMirror(g, dir), Profiles: profiles, ParseMise: launch.ParseMiseTools,
			CacheWarm: func(string) bool { return false }, WarmNotes: func() map[string]string { return nil },
		}
		if db != nil {
			pr.Hygiene = func() (h model.Hygiene) {
				rec, ok, err := failure.ReadHealthRecord(ctx, db, n)
				if err != nil || !ok {
					return h
				}
				return rec.Hygiene()
			}
		}
		f, err := pr.Facts(ctx, false)
		if err != nil {
			unknown(err.Error())
			continue
		}
		for _, r := range recover.AdmissionResults(f) {
			out = append(out, fmt.Sprintf("%s %s %s: %s", n, r.ID, r.Status, r.Detail))
		}
	}
	return out
}
