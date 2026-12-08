package policy

import "strings"

// WithToolchain returns in with the session toolchain (D-085, real paths):
// pathDirs first on Path, readDirs added to ReadPaths. The slices of in are
// not modified.
func (in Inputs) WithToolchain(pathDirs, readDirs []string) Inputs {
	if len(pathDirs) > 0 {
		path := strings.Join(pathDirs, ":")
		if in.Path != "" {
			path += ":" + in.Path
		}
		in.Path = path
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
