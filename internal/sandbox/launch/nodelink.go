package launch

import (
	"bytes"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
)

// D-180: node_modules is installed once per warm version (captureNode) and a Run
// whose dependency inputs are unchanged gets top-level symlinks into it
// (linkNode) instead of its own install. Nothing here fails a Run or a warm-up.

// pnpmRoot reports whether the warm commands of l run pnpm, the only package
// manager whose node_modules is captured.
func pnpmRoot(l LangWarm) bool {
	for _, argv := range l.Commands {
		if len(argv) > 0 && filepath.Base(argv[0]) == "pnpm" {
			return true
		}
	}
	return false
}

// nodePlan is the unit the install of l produces; ok is false when l has none
// (not pnpm, no lockfile, a workspace that cannot be placed again).
func nodePlan(src string, l LangWarm, tool string) (nodemods.Plan, bool) {
	switch {
	case pnpmRoot(l):
		return nodemods.MakePlan(src, l.Dir, langInputFiles(l))
	case nodemods.NpmRoot(l.Commands):
		return nodemods.MakeNpmPlan(src, l.Dir, langInputFiles(l), tool)
	}
	return nodemods.Plan{}, false
}

// loadNodes reads the units recorded in root; a root no longer warmed has none.
func loadNodes(root string, langs []LangWarm) nodemods.Record {
	nodes, _ := nodemods.LoadRecord(root)
	for k := range nodes {
		if !slices.ContainsFunc(langs, func(l LangWarm) bool { return l.Dir == k }) {
			delete(nodes, k)
		}
	}
	return nodes
}

// captureNode moves what the install of l left in src into the version ver.
// A failure is only logged: the Runs of that root then install as before.
func captureNode(src, ver string, l LangWarm, plan nodemods.Plan, nodes nodemods.Record, log *bytes.Buffer) {
	u, err := nodemods.Capture(src, ver, plan, nodemods.Mover{Clone: CloneTree, RemoveAll: removeAllWritable})
	if err != nil {
		fmt.Fprintf(log, "(%s: node_modules not captured: %v)\n", l.Lang, err)
		if _, ok := nodes[l.Dir]; !ok {
			nodes[l.Dir] = plan.Pending()
		}
		return
	}
	nodes[l.Dir] = u
	fmt.Fprintf(log, "(%s: node_modules captured at %d positions)\n", l.Lang, len(u.Members))
}

// linkNode makes the checkout of the Run agree with the leased version's
// units; it returns the language roots now linked.
func linkNode(checkout string, lease *Lease) map[string]bool {
	if lease == nil || checkout == "" {
		return nil
	}
	out := map[string]bool{}
	for root := range nodemods.Sync(lease.Dir, checkout) {
		out[path.Clean(filepath.ToSlash(root))] = true
	}
	return out
}

// skipLinked reports whether the command in io.Dir is an install the linked
// tree makes redundant: a pnpm install (install or i, flags aside) and nothing
// else, so another prepare command in the same root still runs.
func skipLinked(io IO, argv []string, linked map[string]bool) bool {
	if !io.SkipIfLinked || len(argv) < 2 || filepath.Base(argv[0]) != "pnpm" || !linked[path.Clean(filepath.ToSlash(io.Dir))] {
		return false
	}
	for _, a := range argv[1:] {
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a == "install" || a == "i"
	}
	return false
}

// skipProc stands for a command that was not started: it exits 0 at once.
type skipProc struct{ lease *Lease }

func (p *skipProc) Pid() int    { return 0 }
func (p *skipProc) Kill() error { return nil }
func (p *skipProc) Wait() (Exit, error) {
	p.lease.Close()
	return Exit{}, nil
}
