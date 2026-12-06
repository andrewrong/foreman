package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// skipProject records that the project could not be wired (D-306): a failed
// startup line for `foreman status` and a log line. The daemon goes on with the
// other projects; a restart tries this one again. The error text is scrubbed
// of the tokens in cfg.
func (a *App) skipProject(cfg Config, name string, err error) {
	detail := cfg.scrub(err.Error())
	a.Startup = append(a.Startup, recover.Check{Name: "project-" + name, OK: false,
		Detail: "skipped, not served until the next start: " + detail})
	if cfg.Logf != nil {
		cfg.Logf("project %s skipped: %s", name, detail)
	}
}

// scrub removes the tokens of cfg from s.
func (c Config) scrub(s string) string {
	for _, tok := range []string{c.GitHubToken, c.ModelToken} {
		if tok != "" {
			s = strings.ReplaceAll(s, tok, "[redacted]")
		}
	}
	return s
}

// noProjectError is the startup error when every project failed to wire.
func noProjectError(a *App) error {
	var lines []string
	for _, c := range a.Startup {
		if !c.OK && strings.HasPrefix(c.Name, "project-") {
			lines = append(lines, c.String())
		}
	}
	return fmt.Errorf("compose: no project could be wired: %w", errors.New(strings.Join(lines, "; ")))
}
