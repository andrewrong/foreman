package launch

import (
	"bytes"
	"fmt"
	"os"
	"slices"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
)

// D-180: node_modules is installed once per warm version (captureNode) and a Run
// whose dependency inputs are unchanged gets top-level symlinks into it
// (linkNode) instead of its own install. Nothing here fails a Run or a warm-up.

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
	return nodemods.Sync(lease.Dir, checkout)
}

// skipProc stands for a command that was not started: it exits 0 at once.
type skipProc struct{ lease *Lease }

func (p *skipProc) Pid() int    { return 0 }
func (p *skipProc) Kill() error { return nil }
func (p *skipProc) Wait() (Exit, error) {
	p.lease.Close()
	return Exit{}, nil
}

// InstallLinked is the check stage's skip of a prepare install for a process
// inside the sandbox (the session's L0 script, D-673): the same link-or-drop
// against the files checkout has now, then the same judgment. Without a
// nodemods.VersionEnv (no warm version) nothing is skipped.
func InstallLinked(checkout, dir string, argv []string) bool {
	ver := os.Getenv(nodemods.VersionEnv)
	return ver != "" && nodemods.Redundant(dir, argv, nodemods.Sync(ver, checkout))
}
