package check

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// toolVersionArgs is the version command of the tools whose binary or flag is
// not `<name> --version` (D-384).
func toolVersionArgs(name string) []string {
	switch name {
	case "go", "golang":
		return []string{"go", "version"}
	case "rust":
		return []string{"rustc", "--version"}
	case "gitleaks":
		return []string{"gitleaks", "version"}
	case "zig":
		return []string{"zig", "version"} // zig rejects --version (D-410)
	case "nodejs":
		return []string{"node", "--version"}
	}
	return []string{name, "--version"}
}

// ProbeArgvs are the tool probes of the checkout in repoDir (D-384): one
// `mise exec -- <tool> <version flag>` per tool the project declares in
// mise.toml, .mise.toml or .tool-versions, sorted, without duplicates. A tool
// with a backend prefix (npm:tsx, cargo:x) is skipped: it is not a binary of
// that name. A project that declares none has none.
func ProbeArgvs(repoDir string) [][]string {
	names := map[string]bool{}
	for _, f := range []string{"mise.toml", ".mise.toml"} {
		raw, err := os.ReadFile(filepath.Join(repoDir, f))
		if err != nil {
			continue
		}
		var doc struct {
			Tools map[string]any `toml:"tools"`
		}
		if toml.Unmarshal(raw, &doc) != nil {
			continue // an unparsable mise.toml fails every mise command on its own
		}
		for name := range doc.Tools {
			names[name] = true
		}
	}
	if fh, err := os.Open(filepath.Join(repoDir, ".tool-versions")); err == nil {
		defer fh.Close()
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			line, _, _ := strings.Cut(sc.Text(), "#")
			if f := strings.Fields(line); len(f) > 0 {
				names[f[0]] = true
			}
		}
	}
	var out [][]string
	for name := range names {
		if strings.Contains(name, ":") {
			continue
		}
		out = append(out, append([]string{"mise", "exec", "--"}, toolVersionArgs(name)...))
	}
	slices.SortFunc(out, func(a, b []string) int { return strings.Compare(strings.Join(a, " "), strings.Join(b, " ")) })
	return out
}

// probeSteps are the probe steps of the checkout in repoDir; none unless the
// job asks for them and is more than a prepare.
func probeSteps(repoDir string, j l0Job) (out []l0Step) {
	if !j.Probe || j.PrepareOnly {
		return nil
	}
	for _, argv := range ProbeArgvs(repoDir) {
		out = append(out, l0Step{argv: argv, dir: ".", probe: true})
	}
	return out
}

// setupFailure is the Detail of a failed prepare or probe step.
func (st l0Step) setupFailure(shown []string, code int, own string) string {
	if st.probe {
		return fmt.Sprintf("toolchain probe %q failed (exit %d)", strings.Join(shown, " "), code)
	}
	return fmt.Sprintf("L0 prepare %q failed in %s (exit %d; dependency cache not warm?):\n%s", shown[0], st.dir, code, logTail(own))
}

// setup reports a step whose failure is the environment: a prepare or a probe.
func (st l0Step) setup() bool { return st.prepare || st.probe }
