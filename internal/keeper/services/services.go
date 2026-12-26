// Package services reads the keeper's declaration file services.toml
// (spec/design/keeper.yaml, D-136): host services only, unknown keys refused.
package services

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Defaults of the settle, keep and log fields.
const (
	DefaultSettleWait  = 3 * time.Minute
	DefaultSettleEvery = 5 * time.Second
	DefaultSettleOK    = 3
	DefaultKeep        = 5
	DefaultUnhealthy   = 5 * time.Minute
	DefaultLogMax      = 50 << 20
)

// Service is one declared service. Duration fields are strings in the file
// ("3m") and parsed by Load into the non-toml fields.
type Service struct {
	Name string `toml:"-"`
	// Dir is the service directory (current, releases/, run/, logs/); it
	// defaults to <home>/services/<name>, and a migrated service names the
	// directory crew used so keeper takes over the same current.
	Dir string `toml:"dir"`
	Way string `toml:"way"`
	// Compose and Image are for way = "docker" (D-345): the compose file in the
	// repository (default compose.yaml) and the image name tagged with the
	// 7-character commit (default the service name).
	Compose string `toml:"compose"`
	Image   string `toml:"image"`
	// InstallDir and InstallModes are for way = "install" (D-458): the absolute
	// directory artifacts are copied into, and optional octal modes by artifact.
	InstallDir   string            `toml:"install_dir"`
	InstallModes map[string]string `toml:"install_modes"`
	modes        map[string]fs.FileMode
	Repo         string            `toml:"repo"`
	Build        []string          `toml:"build"`
	Artifacts    []string          `toml:"artifacts"`
	Run          []string          `toml:"run"`
	Env          map[string]string `toml:"env"`

	// Verify is the way = "install" check run after copying (D-477); empty: the
	// artifacts must exist and be executable.
	Verify []string `toml:"verify"`

	// EnvFile is a dotenv file holding the env instead of the inline table
	// (D-461); a relative path is under <home>/config. Parse fills Env from it.
	EnvFile string `toml:"env_file"`
	// Health is an http URL on loopback; the service defines what healthy
	// means and keeper reads only the status code (D-140).
	Health string `toml:"health"`
	// Lifecycle is the URL prefix of the service's deploy-time protocol
	// (POST and GET prefix/drain, POST prefix/resume; D-140). Optional; it
	// replaces busy_check.
	Lifecycle       string   `toml:"lifecycle"`
	Boot            bool     `toml:"boot"`
	Deploy          string   `toml:"deploy"`
	DeployPaths     []string `toml:"deploy_paths"`
	DeployHoldPaths []string `toml:"deploy_hold_paths"`
	BusyCheck       []string `toml:"busy_check"`
	// MigrateCheck runs in the new release before the switch; a non-zero exit
	// means a migration is pending, so the owner is asked (like a hold path).
	MigrateCheck      []string `toml:"migrate_check"`
	SettleWaitS       string   `toml:"settle_wait"`
	SettleEveryS      string   `toml:"settle_every"`
	SettleOK          int      `toml:"settle_ok"`
	RestartUnhealthyS string   `toml:"restart_unhealthy"`
	Keep              int      `toml:"keep"`
	ShareBuild        bool     `toml:"share_build"`
	SettleIgnoreHlth  bool     `toml:"settle_ignore_health"`
	LogMax            int64    `toml:"log_max"`

	// The keys below are optional and mostly for a project's own services
	// (D-171). StopGrace is how long a stopping process gets after SIGTERM
	// before SIGKILL; BusyExit the busy_check exit codes that mean "busy"
	// (default 75); BusyMax how long an automatic deploy keeps waiting for an
	// idle service. CIWorkflows names the workflows that must have succeeded on
	// the commit before it is deployed. Migrate runs once per commit, before
	// the first switch, when a file under MigratePaths changed since the live
	// version; MigrateTimeout bounds it. DeployWindow ("22:00-06:00", in
	// DeployZone, default local time) limits when an automatic deploy may start;
	// DeployWindowWeekend replaces it on Saturday and Sunday (D-639).
	StopGraceS      string   `toml:"stop_grace"`
	BusyExit        []int    `toml:"busy_exit"`
	BusyMaxS        string   `toml:"busy_max"`
	CIWorkflows     []string `toml:"ci_workflows"`
	Migrate         []string `toml:"migrate"`
	MigratePaths    []string `toml:"migrate_paths"`
	MigrateTimeoutS string   `toml:"migrate_timeout"`
	DeployWindow    string   `toml:"deploy_window"`
	DeployZone      string   `toml:"deploy_zone"`

	DeployWindowWeekend string `toml:"deploy_window_weekend"`
	// Exclusive refuses a switch while something that is not keeper's child
	// answers on Health: a second instance would collide on the port or on a
	// broker session (used while another manager still runs the service).
	Exclusive bool `toml:"exclusive"`

	StopGrace, BusyMax, MigrateTimeout time.Duration `toml:"-"`
	window                             *window

	SettleWait, SettleEvery, RestartUnhealthy time.Duration `toml:"-"`
	Check                                     Check         `toml:"check"`   // D-480
	Tailnet                                   Tailnet       `toml:"tailnet"` // D-511
	// Ref is the branch to deploy from; empty means the repository's default
	// branch. Only built-in services (foreman) set it.
	Ref string `toml:"-"`
}

type file struct {
	Services map[string]*Service `toml:"services"`
	Tailnet  struct {
		Tool string `toml:"tool"`
	} `toml:"tailnet"` // D-511: the tool of every service
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Load reads and validates the file at p. A missing file declares nothing.
func Load(home, p string) (map[string]*Service, error) {
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]*Service{}, nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(home, string(raw))
}

// Parse is Load over text.
func Parse(home, text string) (map[string]*Service, error) {
	return ParseFS(home, text, os.ReadFile)
}

// ParseFS is Parse with read standing in for the file system (env files).
func ParseFS(home, text string, read func(string) ([]byte, error)) (map[string]*Service, error) {
	return parse(home, text, read, nil, false)
}

// ParseOver is ParseFS for keeper, which also owns built-in services: a
// services.toml entry holding only a tailnet table is merged onto the built-in
// service of that name (an error when there is none), the built-ins the file
// does not declare are added to the result, and a full entry replaces its
// built-in (D-511). The built-ins are not modified.
func ParseOver(home, text string, read func(string) ([]byte, error), builtins map[string]*Service) (map[string]*Service, error) {
	return parse(home, text, read, builtins, true)
}

func parse(home, text string, read func(string) ([]byte, error), builtins map[string]*Service, over bool) (map[string]*Service, error) {
	var f file
	md, err := toml.Decode(text, &f)
	if err != nil {
		return nil, fmt.Errorf("services.toml: %w", err)
	}
	var errs []error
	for _, k := range md.Undecoded() {
		errs = append(errs, fmt.Errorf("unknown key %s", k))
	}
	names := make([]string, 0, len(f.Services))
	for n := range f.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	merged := map[string]*Service{}
	if f.Services == nil {
		f.Services = map[string]*Service{}
	}
	for _, n := range names {
		s := f.Services[n]
		if tailnetOnly(md, n) { // D-511: not a service of its own
			delete(f.Services, n)
			if over {
				if m, err := overrideBuiltin(md, n, builtins[n], s.Tailnet); err != nil {
					errs = append(errs, err)
				} else {
					merged[n] = m
				}
			}
			continue
		}
		s.Name = n
		if s.Tailnet.Tool == "" {
			s.Tailnet.Tool = f.Tailnet.Tool
		}
		if err := s.loadEnvFile(home, read); err != nil {
			errs = append(errs, fmt.Errorf("service %s: %w", n, err))
			continue
		}
		if err := s.Finish(home); err != nil {
			errs = append(errs, fmt.Errorf("service %s: %w", n, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("services.toml: %w", err)
	}
	if over {
		if err := addBuiltins(md, f.Services, merged, builtins, f.Tailnet.Tool); err != nil {
			return nil, err
		}
	}
	return f.Services, nil
}

// overrideBuiltin merges a tailnet-only entry onto a copy of its built-in.
func overrideBuiltin(md toml.MetaData, n string, b *Service, t Tailnet) (*Service, error) {
	if b == nil {
		return nil, fmt.Errorf("service %s: only a tailnet table is given, but %s is not a built-in service to override", n, n)
	}
	m := *b
	m.Tailnet = mergeTailnet(md, n, b.Tailnet, t)
	return &m, nil
}

// addBuiltins adds the built-ins the file does not replace, with the merged
// tailnet override and the global tailnet tool applied.
func addBuiltins(md toml.MetaData, out, merged, builtins map[string]*Service, tool string) error {
	for n, b := range builtins {
		if out[n] != nil {
			continue
		}
		m := merged[n]
		if m == nil {
			c := *b
			m = &c
		}
		if tool != "" && (m.Tailnet.Tool == "" || m.Tailnet.Tool == DefaultTailnetTool) && !toolDefined(md, n) {
			m.Tailnet.Tool = tool
		}
		if err := m.finishTailnet(); err != nil {
			return fmt.Errorf("services.toml: service %s: %w", n, err)
		}
		out[n] = m
	}
	return nil
}

func loopbackHTTP(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")
}

func parseDur(s string, def time.Duration, what string) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s %q is not a positive duration", what, s)
	}
	return d, nil
}

// checkHostFields is what a host service must declare; docker services build
// and run through compose instead.
func (s *Service) checkHostFields(add func(string, ...any)) {
	if len(s.Run) == 0 {
		add("run is empty")
	}
	if len(s.Build) == 0 {
		add("build is empty")
	}
	if len(s.Artifacts) == 0 {
		add("artifacts is empty")
	}
	for _, a := range s.Artifacts {
		if !filepath.IsLocal(a) {
			add("artifact %q is not a relative path inside the workspace", a)
		}
	}
}

// Finish validates s and fills defaults.
func (s *Service) Finish(home string) error {
	if s.External() {
		return s.finishExternal(home)
	}
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !nameRe.MatchString(s.Name) {
		add("name must match %s", nameRe)
	}
	noHost := s.Way == "docker" || s.IsInstall()
	switch s.Way {
	case "host":
		s.dockerOnlyKeys(add)
		s.installOnlyKeys(add)
	case WayInstall:
		s.finishInstall(add)
	case "docker":
		s.installOnlyKeys(add)
		s.finishDocker(add)
	default:
		errs = append(errs, wayError(s.Way))
	}
	if strings.Count(s.Repo, "/") != 1 || strings.HasPrefix(s.Repo, "/") || strings.HasSuffix(s.Repo, "/") || strings.Contains(s.Repo, "..") {
		add("repo %q is not owner/name", s.Repo)
	}
	if !noHost {
		s.checkHostFields(add)
	}
	if s.Deploy == "" {
		s.Deploy = "owner"
	}
	if s.Deploy != "auto" && s.Deploy != "owner" {
		add("deploy %q is not auto or owner", s.Deploy)
	}
	for _, u := range []struct{ key, val string }{{"health", s.Health}, {"lifecycle", s.Lifecycle}} {
		if u.val != "" && !loopbackHTTP(u.val) {
			add("%s %q must be an http URL on 127.0.0.1 or localhost", u.key, u.val)
		}
	}
	if s.Lifecycle != "" && len(s.BusyCheck) > 0 {
		add("lifecycle and busy_check are exclusive: a service with a lifecycle is drained, not polled")
	}
	if s.Keep == 0 {
		s.Keep = DefaultKeep
	}
	if s.SettleOK == 0 {
		s.SettleOK = DefaultSettleOK
	}
	if s.Keep < 0 || s.SettleOK < 0 {
		add("keep and settle_ok must not be negative")
	}
	if s.LogMax == 0 {
		s.LogMax = DefaultLogMax
	}
	for _, d := range []struct {
		src  string
		def  time.Duration
		dst  *time.Duration
		name string
	}{{s.SettleWaitS, DefaultSettleWait, &s.SettleWait, "settle_wait"}, {s.SettleEveryS, DefaultSettleEvery, &s.SettleEvery, "settle_every"},
		{s.RestartUnhealthyS, DefaultUnhealthy, &s.RestartUnhealthy, "restart_unhealthy"}} {
		var err error
		if *d.dst, err = parseDur(d.src, d.def, d.name); err != nil {
			errs = append(errs, err)
		}
	}
	if s.Dir == "" {
		s.Dir = filepath.Join(home, "services", s.Name)
	}
	if err := s.finishDeploy(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(append(errs, s.finishCheck(), s.finishTailnet())...)
}

// Decision is what a merge means for a service.
type Decision int

// The outcomes of Decide.
const (
	Skip Decision = iota // not affected, or not deploy=auto
	Auto                 // deploy now
	Hold                 // touches a hold path: ask the owner
)

// Decide judges changed (repo-relative paths of a merge). Hold paths win over
// deploy paths; empty deploy_paths means every change deploys. The second
// result is the files that hit a hold path.
func (s *Service) Decide(changed []string) (Decision, []string) {
	if s.Deploy != "auto" {
		return Skip, nil
	}
	if hits := matching(s.DeployHoldPaths, changed); len(hits) > 0 {
		return Hold, hits
	}
	if len(s.DeployPaths) == 0 || len(matching(s.DeployPaths, changed)) > 0 {
		return Auto, nil
	}
	return Skip, nil
}

func matching(patterns, files []string) []string {
	var hits []string
	for _, f := range files {
		if slices.ContainsFunc(patterns, func(p string) bool { return Match(p, f) }) {
			hits = append(hits, f)
		}
	}
	return hits
}

// Match reports whether file is selected by pattern: a directory prefix
// ("db/migrations/" or "db/migrations/**"), or a path.Match glob on the whole
// path, where "**" also matches across directories.
func Match(pattern, file string) bool {
	pattern = strings.TrimPrefix(pattern, "./")
	if dir, ok := strings.CutSuffix(pattern, "/**"); ok {
		return file == dir || strings.HasPrefix(file, dir+"/")
	}
	if strings.HasSuffix(pattern, "/") {
		return strings.HasPrefix(file, pattern)
	}
	if strings.Contains(pattern, "**") {
		re := regexp.QuoteMeta(pattern)
		re = strings.ReplaceAll(re, `\*\*/`, `(.*/)?`)
		re = strings.ReplaceAll(re, `\*\*`, `.*`)
		re = strings.ReplaceAll(re, `\*`, `[^/]*`)
		ok, _ := regexp.MatchString("^"+re+"$", file)
		return ok
	}
	if ok, _ := path.Match(pattern, file); ok {
		return true
	}
	return file == pattern
}

// CheckRepos refuses services whose repo is not one foreman serves
// (projects/<p>.toml github_repo): keeper deploys only reviewed, merged code.
func CheckRepos(all map[string]*Service, served []string) error {
	var errs []error
	for _, s := range all {
		if !s.External() && !slices.Contains(served, s.Repo) {
			errs = append(errs, fmt.Errorf("service %s: repo %s is not a foreman project", s.Name, s.Repo))
		}
	}
	sort.Slice(errs, func(i, j int) bool { return errs[i].Error() < errs[j].Error() })
	return errors.Join(errs...)
}
