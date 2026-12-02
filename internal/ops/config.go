package ops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Schema is the only accepted value of ops.toml's schema key.
const Schema = "foreman.ops/1"

// ConfigFile is the tracked per-repo file at the repository root; LocalFile is
// the untracked machine-local overlay.
const (
	ConfigFile = "ops.toml"
	LocalFile  = ".local/ops.toml"
)

// Config is ops.toml (spec/design/ops.yaml).
type Config struct {
	Schema  string        `toml:"schema"`
	Base    string        `toml:"base"`
	Verify  VerifyConfig  `toml:"verify"`
	Privacy PrivacyConfig `toml:"privacy"`

	// StateDir is machine-local: from .local/ops.toml or the environment;
	// empty means <git dir>/foreman-ops.
	StateDir string `toml:"-"`
}

// VerifyConfig configures foreman verify.
type VerifyConfig struct {
	GoMaxProcs int      `toml:"gomaxprocs"`
	Always     []string `toml:"always"`
	Suites     []Suite  `toml:"suite"`
	Steps      []Step   `toml:"step"`
}

// Suite is a conditional test suite: it runs when a changed path is under one
// of the When prefixes.
type Suite struct {
	Name     string   `toml:"name"`
	Packages []string `toml:"packages"`
	When     []string `toml:"when"`
}

// Step is an extra command; Run is an argv, never a shell line.
type Step struct {
	Name string   `toml:"name"`
	Run  []string `toml:"run"`
}

// PrivacyConfig configures the privacy step of verify.
type PrivacyConfig struct {
	Allow string `toml:"allow"`
	// Literals are owner-specific strings; machine-local only.
	Literals []string `toml:"literals"`
}

// local is the overlay file's content.
type local struct {
	Base     string `toml:"base"`
	StateDir string `toml:"state_dir"`
	Privacy  struct {
		Literals []string `toml:"literals"`
	} `toml:"privacy"`
}

// ErrNoConfig means the repository has no ops.toml.
var ErrNoConfig = errors.New("no ops.toml at the repository root")

// Load reads and validates <root>/ops.toml, then applies the machine-local
// overlay and environment.
func Load(root string) (Config, error) {
	var c Config
	md, err := toml.DecodeFile(filepath.Join(root, ConfigFile), &c)
	if errors.Is(err, os.ErrNotExist) {
		return c, ErrNoConfig
	}
	if err != nil {
		return c, fmt.Errorf("ops.toml: %w", err)
	}
	if un := md.Undecoded(); len(un) > 0 {
		return c, fmt.Errorf("ops.toml: unknown key %s", un[0])
	}
	if err := c.validate(); err != nil {
		return c, fmt.Errorf("ops.toml: %w", err)
	}
	if c.Base == "" {
		c.Base = "main"
	}
	if c.Verify.GoMaxProcs == 0 {
		c.Verify.GoMaxProcs = 2
	}
	if c.Privacy.Allow == "" {
		c.Privacy.Allow = ".privguard/allow.yaml"
	}
	if err := c.applyLocal(root); err != nil {
		return c, err
	}
	if d := os.Getenv("FOREMAN_OPS_STATE_DIR"); d != "" {
		c.StateDir = d
	}
	for _, lit := range strings.Split(os.Getenv("FOREMAN_PRIVGUARD_EXTRA"), ",") {
		if lit = strings.TrimSpace(lit); lit != "" {
			c.Privacy.Literals = append(c.Privacy.Literals, lit)
		}
	}
	return c, nil
}

func (c *Config) applyLocal(root string) error {
	var l local
	md, err := toml.DecodeFile(filepath.Join(root, LocalFile), &l)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", LocalFile, err)
	}
	if un := md.Undecoded(); len(un) > 0 {
		return fmt.Errorf("%s: unknown key %s", LocalFile, un[0])
	}
	if l.Base != "" {
		c.Base = l.Base
	}
	c.StateDir = l.StateDir
	c.Privacy.Literals = append(c.Privacy.Literals, l.Privacy.Literals...)
	return nil
}

func (c Config) validate() error {
	if c.Schema != Schema {
		return fmt.Errorf("schema must be %q", Schema)
	}
	if len(c.Privacy.Literals) > 0 {
		return errors.New("privacy.literals is machine-local: put it in " + LocalFile)
	}
	if c.Verify.GoMaxProcs < 0 {
		return errors.New("verify.gomaxprocs must be positive")
	}
	if c.Privacy.Allow != "" && !relative(c.Privacy.Allow) {
		return errors.New("privacy.allow must be a repo-relative path")
	}
	for _, p := range c.Verify.Always {
		if err := checkPattern(p); err != nil {
			return err
		}
	}
	for _, s := range c.Verify.Suites {
		if err := s.validate(); err != nil {
			return err
		}
	}
	for _, s := range c.Verify.Steps {
		if err := s.validate(); err != nil {
			return err
		}
	}
	return nil
}

func checkPattern(p string) error {
	if !strings.HasPrefix(p, "./") {
		return fmt.Errorf("package pattern %q must start with ./", p)
	}
	return nil
}

func relative(p string) bool {
	return p != "" && !filepath.IsAbs(p) && !strings.HasPrefix(p, "~") && !strings.Contains(p, "..") && !strings.Contains(p, ":\\")
}

func (s Suite) validate() error {
	if s.Name == "" || len(s.Packages) == 0 || len(s.When) == 0 {
		return errors.New("verify.suite needs name, packages and when")
	}
	for _, p := range s.Packages {
		if err := checkPattern(p); err != nil {
			return err
		}
	}
	for _, w := range s.When {
		if !relative(w) {
			return fmt.Errorf("verify.suite %s: when %q must be a repo-relative path prefix", s.Name, w)
		}
	}
	return nil
}

func (s Step) validate() error {
	if s.Name == "" || len(s.Run) == 0 {
		return errors.New("verify.step needs name and run")
	}
	for _, a := range s.Run {
		if filepath.IsAbs(a) || strings.HasPrefix(a, "~") || strings.Contains(a, ":\\") {
			return fmt.Errorf("verify.step %s: absolute path %q is not allowed in a tracked file", s.Name, a)
		}
	}
	return nil
}
