package services

import (
	"os"
	"path/filepath"
	"sort"
)

// ForRepo is the services that deploy repo, by name. A repo may run several
// (each with its own deploy_paths): what is merged to it is live only when the
// service it changes is deployed (D-415).
func ForRepo(all map[string]*Service, repo string) []*Service {
	var out []*Service
	for _, s := range all {
		if s.Repo == repo {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// AnyAffected reports whether a change to files needs a deploy of any of ss.
func AnyAffected(ss []*Service, files []string) bool {
	for _, s := range ss {
		if s.Affected(files) {
			return true
		}
	}
	return false
}

// CurrentSHA is the commit the service runs: the version its current link
// points at; "" when there is none.
func CurrentSHA(s *Service) string {
	t, err := os.Readlink(filepath.Join(s.Dir, "current"))
	if err != nil {
		return ""
	}
	return filepath.Base(t)
}
