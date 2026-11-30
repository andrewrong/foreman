package schema

// Language profiles (D-020, D-135): profiles/<lang>/profile.toml and rules.md
// of foreman's own repository, read into model.Profile values. They are data
// of the repository (CD-03), changed by PR like prompts/; the daemon reads the
// directory its binary ships with (see app.ProfilesDir).

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/BurntSushi/toml"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// profileFile is profile.toml.
type profileFile struct {
	Lang          string            `toml:"lang"`
	Markers       []string          `toml:"markers"`
	RequireAlso   []string          `toml:"require_also"`
	Exts          []string          `toml:"exts"`
	Generated     []string          `toml:"generated"`
	Tools         []string          `toml:"tools"`
	L0            [][]string        `toml:"l0"`
	Full          [][]string        `toml:"full"`
	FullOn        []string          `toml:"full_on"`
	Prepare       [][]string        `toml:"prepare"`
	Warm          [][]string        `toml:"warm"`
	Caches        map[string]string `toml:"caches"`
	OptionalTools map[string]string `toml:"optional_tools"`
}

// LoadProfiles reads every <lang>/profile.toml (with its rules.md) of fsys. An unknown
// key, a directory name that differs from lang, a missing marker, extension,
// l0 or full is an error.
func LoadProfiles(fsys fs.FS) ([]model.Profile, error) {
	dirs, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var out []model.Profile
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		p, err := loadOne(fsys, d.Name())
		if err != nil {
			return nil, fmt.Errorf("profiles/%s: %w", d.Name(), err)
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Lang < out[j].Lang })
	return out, nil
}

func loadOne(fsys fs.FS, dir string) (model.Profile, error) {
	raw, err := fs.ReadFile(fsys, dir+"/profile.toml")
	if err != nil {
		return model.Profile{}, err
	}
	var f profileFile
	md, err := toml.Decode(string(raw), &f)
	if err != nil {
		return model.Profile{}, err
	}
	if u := md.Undecoded(); len(u) > 0 {
		return model.Profile{}, fmt.Errorf("unknown key %s", u[0])
	}
	switch {
	case f.Lang != dir:
		return model.Profile{}, fmt.Errorf("lang %q differs from the directory name", f.Lang)
	case len(f.Markers) == 0 || len(f.Exts) == 0:
		return model.Profile{}, fmt.Errorf("markers and exts are required")
	case len(f.L0) == 0 || len(f.Full) == 0:
		return model.Profile{}, fmt.Errorf("l0 and full are required")
	}
	rules, err := fs.ReadFile(fsys, dir+"/rules.md")
	if err != nil {
		return model.Profile{}, err
	}
	return model.Profile{Lang: f.Lang, Markers: f.Markers, RequireAlso: f.RequireAlso, Exts: f.Exts, Generated: f.Generated,
		Tools: f.Tools, L0: f.L0, Full: f.Full, FullOn: f.FullOn, Prepare: f.Prepare, Warm: f.Warm, Caches: f.Caches,
		OptionalTools: f.OptionalTools, Rules: string(rules)}, nil
}

// ProfilesEnv names the directory to read the profiles from; it wins over the
// search of FindProfilesDir.
const ProfilesEnv = "FOREMAN_PROFILES_DIR"

// FindProfilesDir finds foreman's profiles/ directory: ProfilesEnv, else the
// first <dir>/profiles with go/profile.toml in it among the directory of the
// running binary and its three ancestors (a build in the repository, or a
// release directory shipping profiles/ beside the binary). Empty when none.
func FindProfilesDir() string {
	if d := os.Getenv(ProfilesEnv); d != "" {
		return d
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	dir := filepath.Dir(exe)
	for i := 0; i < 4; i++ {
		cand := filepath.Join(dir, "profiles")
		if _, err := os.Stat(filepath.Join(cand, "go", "profile.toml")); err == nil {
			return cand
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// LoadDefaultProfiles reads the profiles of FindProfilesDir. No directory is
// not an error: the daemon then behaves as before D-135 (the project's l0 as
// configured, no language rules) and says so in its startup checks.
func LoadDefaultProfiles() (ps []model.Profile, dir string, err error) {
	if dir = FindProfilesDir(); dir == "" {
		return nil, "", nil
	}
	ps, err = LoadProfiles(os.DirFS(dir))
	return ps, dir, err
}

// ProfileOverrides is the project's [profile.<lang>] tables; the legacy
// top-level l0 is [profile.go] l0 (D-135), unless that is set too (validation
// refuses both).
func ProfileOverrides(p Project) map[string]model.ProfileOverride {
	out := map[string]model.ProfileOverride{}
	for lang, t := range p.Profile {
		out[lang] = model.ProfileOverride{L0: t.L0, Full: t.Full}
	}
	if o := out["go"]; len(p.L0) > 0 && o.L0 == nil {
		l0 := p.L0
		o.L0 = &l0
		out["go"] = o
	}
	return out
}
