package policy

import "strings"

// fullPath is the session PATH (D-532): the project toolchain dirs, then
// NodeDir, then the base Path.
func (in Inputs) fullPath() string {
	parts := append([]string{}, in.toolDirs...)
	for _, p := range []string{in.nodeDir, in.Path} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ":")
}

// WithNodeDir returns p with dir as NodeDir (D-532): after the toolchain dirs,
// before the base PATH. dir must be an absolute path (resolved like the other
// PATH entries); empty clears it.
func (p Policy) WithNodeDir(dir string) (Policy, error) {
	p.in.nodeDir = ""
	if dir == "" {
		return p, nil
	}
	real, err := (&resolver{}).pathList(dir)
	if err != nil {
		return p, err
	}
	p.in.nodeDir = real
	return p, nil
}

// WithToolchain returns in with the session toolchain (D-085, real paths):
// pathDirs first on Path, readDirs added to ReadPaths. The slices of in are
// not modified.
func (in Inputs) WithToolchain(pathDirs, readDirs []string) Inputs {
	if len(pathDirs) > 0 {
		in.toolDirs = append(append([]string{}, pathDirs...), in.toolDirs...)
	}
	in.ReadPaths = append(append([]string{}, in.ReadPaths...), readDirs...)
	return in
}

// WithToolchainEnv returns in with the toolchain variables env (D-346), which
// Env emits unless the name is reserved or a language cache variable. The map
// of in is not modified.
func (in Inputs) WithToolchainEnv(env map[string]string) Inputs {
	if len(env) == 0 {
		return in
	}
	merged := map[string]string{}
	for k, v := range in.ToolEnv {
		merged[k] = v
	}
	for k, v := range env {
		merged[k] = v
	}
	in.ToolEnv = merged
	return in
}
