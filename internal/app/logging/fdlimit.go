package logging

import (
	"log/slog"

	"golang.org/x/sys/unix"
)

// maxFileLimit caps the soft RLIMIT_NOFILE foreman asks for.
const maxFileLimit = 65536

// fileLimitTarget is the soft open-file limit to ask for: the hard limit,
// capped at maxFileLimit and, when the platform has one (kern.maxfilesperproc
// on darwin; zero means none), at kern. It never lowers cur.
func fileLimitTarget(cur, hard, kern uint64) uint64 {
	t := min(hard, maxFileLimit)
	if kern > 0 {
		t = min(t, kern)
	}
	return max(t, cur)
}

// RaiseFileLimit raises this process's soft RLIMIT_NOFILE (D-603). A daemon
// started from a terminal gets 256 on macOS, and a mirror with hundreds of packs
// plus a few concurrent git processes exhausts that ("Too many open files").
// Children (git, coder sessions) inherit the new limit. It logs one line with
// the values before and after, or a warning when the limit cannot be raised
// (the process then runs with what it has).
func RaiseFileLimit(log *slog.Logger) (before, after uint64) {
	var rl unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &rl); err != nil {
		log.Warn("open-file limit unreadable", "err", err)
		return 0, 0
	}
	before, after = rl.Cur, rl.Cur
	if want := fileLimitTarget(rl.Cur, rl.Max, kernelFileLimit()); want > before {
		if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &unix.Rlimit{Cur: want, Max: rl.Max}); err != nil {
			log.Warn("open-file limit not raised", "from", before, "to", want, "err", err)
			return before, before
		}
		after = want
	}
	log.Info("open-file limit (RLIMIT_NOFILE soft) raised for children", "before", before, "after", after)
	return before, after
}
