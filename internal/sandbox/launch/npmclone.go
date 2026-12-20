package launch

import "github.com/andrewrong/foreman/internal/sandbox/nodemods"

// cloneNpm replaces the plain `npm ci` of a prepare step by a clone of the warmed
// node_modules (D-554); true means the command is not to run. Unlike a pnpm tree
// the npm one is never linked: npm ci writes through links into the shared tree.
func (l Launcher) cloneNpm(checkout string, lease *Lease, argv []string, io IO, env []string) bool {
	if lease == nil || checkout == "" || !io.SkipIfLinked {
		return false
	}
	clone := l.CloneDir
	if clone == nil {
		clone = cloneDir
	}
	return nodemods.TryCloneNpm(lease.Dir, checkout, io.Dir, argv, env, clone, io.Stdout)
}
