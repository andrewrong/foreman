package git

import "slices"

// SeeAll returns args with the options that stop a repository from hiding a
// change from the command reading it; every git diff, log and status a gate
// relies on goes through it.
//
// A tracked .gitmodules with "ignore = all" (or diff.ignoreSubmodules) drops a
// moved submodule pointer from diff, log, show and even diff-tree; only the
// command line option overrides both. A list of paths also turns rename
// detection off: it would name only the new path of a moved file.
func SeeAll(args ...string) []string {
	i := 0
	for i+1 < len(args) && (args[i] == "-c" || args[i] == "-C") {
		i += 2
	}
	if i >= len(args) {
		return args
	}
	var add []string
	switch args[i] {
	case "diff", "diff-tree", "diff-index", "diff-files", "log", "show":
		add = append(add, "--ignore-submodules=none")
		if slices.Contains(args, "--name-only") || slices.Contains(args, "--name-status") {
			add = append(add, "--no-renames")
		}
	case "status":
		add = append(add, "--ignore-submodules=none")
	default:
		return args
	}
	return slices.Insert(slices.Clone(args), i+1, add...)
}
