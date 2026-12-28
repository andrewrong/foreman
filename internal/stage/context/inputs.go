package context

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/validate"
)

// InputRef is one real sample of external input the requirement window
// attached to the draft (D-522). Sample is the raw text; Path is where the
// session finds it, a stable file of the run directory that is never committed.
type InputRef struct {
	Name, Kind, Source, CapturedAt string
	Sample, Unavailable            string
	Path                           string
	// Proven says the fake judge passed Sample (D-666); only then may the
	// session copy the file into the repository.
	Proven bool
}

var (
	unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	fakeMark   = regexp.MustCompile(`(?i)\.fake`)
)

// InputPath is the file the i-th sample (0-based) is written to in runDir.
func InputPath(runDir string, i int, name string) string {
	name = strings.Trim(unsafeName.ReplaceAllString(name, "_"), "._")
	if name == "" {
		name = "input"
	}
	return filepath.Join(runDir, "inputs", fmt.Sprintf("%02d-%s", i+1, name))
}

// WithInputPaths fills the Path of every sample in runDir.
func WithInputPaths(runDir string, in []InputRef) []InputRef {
	out := make([]InputRef, len(in))
	for i, r := range in {
		r.Path = InputPath(runDir, i, r.Name)
		if r.Proven {
			name := r.Name
			if ext := filepath.Ext(name); ext == ".json" || ext == ".jsonl" || ext == ".txt" {
				name = strings.TrimSuffix(name, ext)
			}
			r.Path = InputPath(runDir, i, name) + ".fake." + validate.SampleFormat(r.Sample)
		} else { // a plain name must not read as a faked one
			r.Path = filepath.Join(filepath.Dir(r.Path), fakeMark.ReplaceAllString(filepath.Base(r.Path), "_fake"))
		}
		out[i] = r
	}
	return out
}

// writeInputs writes the samples to their paths.
func writeInputs(in []InputRef) error {
	for _, r := range in {
		if r.Sample == "" || r.Path == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(r.Path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(r.Path, []byte(r.Sample), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// inputSections renders the samples and the assumptions of the requirement
// (D-522): the coder is told to test against the real samples, the reviewer to
// check that the tests do.
func inputSections(section func(string, ...string), in Input, reviewer bool) {
	if len(in.Inputs) > 0 {
		var lines []string
		if reviewer {
			lines = append(lines, "The requirement window captured these samples of the external input the change consumes. Check that the tests parse or use them: a copy under testdata is fine only for a sample marked faked, and a copy of one not proven fake is a blocking finding. A test that only uses a fixture of another shape, invented by the coder, is a finding; so is an edge case visible in a sample (absent field, disabled entry, remaining versus used) that no test covers.")
		} else {
			lines = append(lines, "The requirement window captured these samples of the external input the change consumes. You run offline, so these files are all you have of the real format. Your tests must use them: copy a file marked faked into testdata and read it; for a file not proven fake write an invented fixture of the same shape. Cover every edge case visible in a sample: absent fields, disabled entries, remaining versus used. The files are not committed.")
		}
		for _, r := range in.Inputs {
			head := fmt.Sprintf("- %s (%s)", r.Name, r.Kind)
			if r.Source != "" {
				head += ", from `" + r.Source + "`"
			}
			if r.CapturedAt != "" {
				head += ", captured " + r.CapturedAt
			}
			if r.Sample != "" {
				head += ": `" + r.Path + "`"
				if r.Proven {
					head += " (faked, may be copied unchanged to testdata)"
				} else {
					head += " (not proven fake: do not copy it or any value from it; write an invented fixture of the same shape)"
				}
			} else {
				head += ": no sample, " + strings.TrimSpace(r.Unavailable) + ". Say in your work which format you assumed."
			}
			lines = append(lines, head)
		}
		section("Real input samples", lines...)
	}
	if len(in.Assumptions) > 0 {
		lead := "The requirement window did not verify these; treat them as unproven."
		if reviewer {
			lead += " Check that the change does not rely on one silently."
		}
		section("Unverified assumptions", append([]string{lead}, bullets(in.Assumptions)...)...)
	}
}
