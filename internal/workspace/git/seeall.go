package git

import "slices"

// noAttributes makes git read .gitattributes from the empty tree.
const noAttributes = "--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// SeeAll returns args with the options that stop a repository from hiding a
// change from the command reading it; every git diff, log and status a gate
// relies on goes through it.
//
// A tracked .gitmodules with "ignore = all" (or diff.ignoreSubmodules) drops a
// moved submodule pointer from diff, log, show and even diff-tree; only the
// command line option overrides both. A list of paths also turns rename
// detection off: it would name only the new path of a moved file.
//
// The repository's attributes (-diff, binary, textconv and diff drivers) blank
// or rewrite the text of a diff, so a diff reads its attributes from the empty
// tree: git then decides what is binary by content alone (D-701). Merges do not
// pass through here and keep theirs.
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
		add = append(add, "--ignore-submodules=none", "--no-ext-diff", "--no-textconv")
		if slices.Contains(args, "--name-only") || slices.Contains(args, "--name-status") {
			add = append(add, "--no-renames")
		}
	case "status":
		add = append(add, "--ignore-submodules=none")
	default:
		return args
	}
	out := slices.Insert(slices.Clone(args), i+1, add...)
	if args[i] != "status" {
		out = slices.Insert(out, i, noAttributes)
	}
	return out
}
