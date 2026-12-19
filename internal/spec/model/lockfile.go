package model

import "strings"

// lockfileSignatures are the lines a package manager prints when a frozen
// install finds the lockfile does not match the manifest (D-544), each taken
// from the tool's real output: the lockfile is the coder's to regenerate. A
// missing cache entry, a network failure or EPERM is none of these.
func lockfileSignatures() []struct{ manager, text string } {
	return []struct{ manager, text string }{
		{"pnpm", "ERR_PNPM_FROZEN_LOCKFILE_WITH_OUTDATED_LOCKFILE"},
		{"pnpm", "ERR_PNPM_OUTDATED_LOCKFILE"},
		{"bun", "lockfile had changes, but lockfile is frozen"},
		{"npm", "can only install packages when your package.json and package-lock.json or npm-shrinkwrap.json are in sync"},
		{"yarn", "Your lockfile needs to be updated, but yarn was run with `--frozen-lockfile`"},
	}
}

// LockfileMismatch names the package manager whose output proves the
// repository's lockfile is out of date with its manifest, or "".
func LockfileMismatch(out string) string {
	for _, s := range lockfileSignatures() {
		if strings.Contains(out, s.text) {
			return s.manager
		}
	}
	return ""
}
