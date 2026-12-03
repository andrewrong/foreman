package schema

import (
	"reflect"
	"sort"
)

// RestartFiles lists the config files (relative to Dir, slash separated) in
// which cur differs from baked, the configuration foremand started with, in a
// key that foremand cannot apply while it runs (D-161). The keys it can apply
// live are the project's pr.body_append, pr.body_must_match, pr.body_check and pr.body_derive: the PR stage
// reads them from the reloaded configuration on every Run. Everything else is
// baked into the wiring at start (listen address, sandbox, roles, notify, L0
// commands, ...), so a change to it needs a restart and is reported, never
// silently ignored. A project file that was added or removed counts.
func RestartFiles(baked, cur *Effective) []string {
	var out []string
	if !reflect.DeepEqual(baked.Runtime, cur.Runtime) {
		out = append(out, RuntimeFile)
	}
	if !reflect.DeepEqual(baked.Roles, cur.Roles) {
		out = append(out, RolesFile)
	}
	if !reflect.DeepEqual(baked.Notify, cur.Notify) {
		out = append(out, NotifyFile)
	}
	names := map[string]bool{}
	for n := range baked.Projects {
		names[n] = true
	}
	for n := range cur.Projects {
		names[n] = true
	}
	for n := range names {
		b, hadB := baked.Projects[n]
		c, hasC := cur.Projects[n]
		if hadB && hasC {
			c.PR = b.PR // applied live
		}
		if hadB != hasC || !reflect.DeepEqual(b, c) {
			out = append(out, ProjectsDir+"/"+n+projectExt)
		}
	}
	sort.Strings(out)
	return out
}
