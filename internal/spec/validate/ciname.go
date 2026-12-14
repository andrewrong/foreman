package validate

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// ciNameProblems rejects a verify=ci item naming something that is neither a
// job nor a workflow of the project's workflow files (D-435), listing the valid
// names. When the files cannot be read, or there are none, nothing is checked.
func ciNameProblems(outcome []model.Acceptance, env LocalEnv) []string {
	if env.Workflows == nil {
		return nil
	}
	files, err := env.Workflows()
	names := workflowNames(files)
	if err != nil || len(names) == 0 {
		return nil
	}
	var out []string
	for i, a := range outcome {
		if a.Verify != model.VerifyCI {
			continue
		}
		for _, j := range model.CIJobs(a.VerifyDetail) {
			if !slices.Contains(names, j) {
				out = append(out, fmt.Sprintf("outcome[%d].verify_detail: E-ACC.ci.jobs: %s: %q is neither a job nor a workflow name in .github/workflows; valid names: %s (D-435)",
					i, a.ID, j, strings.Join(names, ", ")))
			}
		}
	}
	return out
}

// workflowNames are the workflow names (the `name:` key, else the file's base
// name as GitHub shows it) and job names (the job's `name:`, else its key) of
// the workflow files, sorted and distinct. A file that does not parse adds none.
func workflowNames(files map[string]string) []string {
	var names []string
	for file, text := range files {
		var w struct {
			Name string `yaml:"name"`
			Jobs map[string]struct {
				Name string `yaml:"name"`
			} `yaml:"jobs"`
		}
		if yaml.Unmarshal([]byte(text), &w) != nil {
			continue
		}
		base := path.Base(file)
		names = append(names, cmp.Or(w.Name, strings.TrimSuffix(base, path.Ext(base))))
		for key, j := range w.Jobs {
			names = append(names, key, cmp.Or(j.Name, key))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
