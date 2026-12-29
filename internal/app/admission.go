package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/onboard"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// AdmissionLines is the D-323 surface of `foreman config check`: S1 (offline
// build and test) of every served project, read from the project's mirror.
// It runs no L0 and writes nothing; what cannot be read is shown as unknown,
// never as a pass.
func AdmissionLines(ctx context.Context, home string, eff *schema.Effective) []string {
	profiles, perr := schema.LoadEmbedded()
	var names []string
	for n, p := range eff.Projects {
		if !p.TrackingOnly {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		unknown := func(why string) {
			out = append(out, fmt.Sprintf("%s S1 unknown: %s", n, why))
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
		pr := onboard.LangProbe{
			Tree: session.OpenMirror(g, dir), Profiles: profiles, ParseMise: launch.ParseMiseTools,
			CacheWarm: func(string) bool { return false }, WarmNotes: func() map[string]string { return nil },
		}
		f, err := pr.Facts(ctx, false)
		if err != nil {
			unknown(err.Error())
			continue
		}
		for _, r := range onboard.AdmissionResults(f) {
			out = append(out, fmt.Sprintf("%s %s %s: %s", n, r.ID, r.Status, r.Detail))
		}
	}
	return out
}
