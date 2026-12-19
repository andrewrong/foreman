package check

import (
	"github.com/andrewrong/foreman/internal/spec/model"
)

// lockfileReason is what the coder reads: the fix, then the original output.
func lockfileReason(manager, out string) string {
	return "The " + manager + " lockfile does not match the repository's manifest (package.json or its packageManager field), " +
		"so the frozen install failed; regenerate the lockfile with the package manager version the repository declares " +
		"(packageManager in package.json, mise.toml) and commit it.\n\n" + logTail(out)
}

// lockfileFailure reports whether a failed command is the coder's own prepare
// whose output proves a lockfile mismatch. Only the coder's check opts in
// (l0Job.Coder): health, base and acceptance runs have no coder to fix it.
func lockfileFailure(r l0Job, st l0Step, out string) bool {
	return st.prepare && r.Coder && model.LockfileMismatch(out) != ""
}

// lockfileEvent is the requirement failure the coder reads.
func lockfileEvent(env Env, head, raw string) model.Event {
	out := env.redact(raw)
	return model.Event{Name: model.EventCheckFail, Head: head, FailingTests: []string{"lockfile"},
		LogTail: lockfileReason(model.LockfileMismatch(out), out)}
}

// setupFailureEvent classifies a failed prepare or probe: installing from the
// warmed store failing is the environment, not the change, unless the coder's
// lockfile is out of date with its manifest (D-544).
func setupFailureEvent(env Env, r l0Job, st l0Step, head string, shown []string, code int, log, own string) model.Event {
	if lockfileFailure(r, st, own) {
		return lockfileEvent(env, head, own)
	}
	return model.Event{Name: model.EventInfra, Head: head, LogTail: logTail(env.redact(log)),
		Detail: st.setupFailure(shown, code, env.redact(own))}
}
