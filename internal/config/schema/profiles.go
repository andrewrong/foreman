package schema

// Language profiles (D-020, D-135): profiles/<lang>/profile.toml and rules.md
// of foreman's own repository, read into model.Profile values. They are data
// of the repository (CD-03), changed by PR like prompts/; the daemon reads the
// embedded in the binary (package profiles).

import (
	"fmt"
	"io/fs"
	"sort"

	"github.com/BurntSushi/toml"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/profiles"
)

// profileFile is profile.toml.
type profileFile struct {
	Lang          string            `toml:"lang"`
	Markers       []string          `toml:"markers"`
	RequireAlso   []string          `toml:"require_also"`
	FoldNested    bool              `toml:"fold_nested"`
	Exts          []string          `toml:"exts"`
	Generated     []string          `toml:"generated"`
	Tools         []string          `toml:"tools"`
	ToolEnv       []string          `toml:"tool_env"`
	L0            [][]string        `toml:"l0"`
	Full          [][]string        `toml:"full"`
	FullOn        []string          `toml:"full_on"`
	Prepare       [][]string        `toml:"prepare"`
	Warm          [][]string        `toml:"warm"`
	Fetch         [][]string        `toml:"fetch"`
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
	return model.Profile{Lang: f.Lang, Markers: f.Markers, RequireAlso: f.RequireAlso, FoldNested: f.FoldNested, ToolEnv: f.ToolEnv, Exts: f.Exts, Generated: f.Generated,
		Tools: f.Tools, L0: f.L0, Full: f.Full, FullOn: f.FullOn, Prepare: f.Prepare, Warm: f.Warm, Fetch: f.Fetch, Caches: f.Caches,
		OptionalTools: f.OptionalTools, Rules: string(rules)}, nil
}

// LoadEmbedded reads the profiles embedded in the binary (package profiles).
func LoadEmbedded() ([]model.Profile, error) { return LoadProfiles(profiles.FS) }

// ProfileOverrides is the project's [profile.<lang>] tables; the legacy
// top-level l0 is [profile.go] l0 (D-135), unless that is set too (validation
// refuses both).
func ProfileOverrides(p Project) map[string]model.ProfileOverride {
	out := map[string]model.ProfileOverride{}
	for lang, t := range p.Profile {
		out[lang] = model.ProfileOverride{L0: t.L0, Full: t.Full, Roots: t.Roots, ExcludeRoots: t.ExcludeRoots}
	}
	var wide [][]string
	for _, c := range p.CI {
		if len(c.L0) > 0 {
			wide = append(wide, c.L0)
		}
	}
	if len(wide) > 0 {
		out[model.ProjectWide] = model.ProfileOverride{L0: &wide}
	}
	if o := out["go"]; len(p.L0) > 0 && o.L0 == nil {
		l0 := p.L0
		o.L0 = &l0
		out["go"] = o
	}
	return out
}
