package model

import "path"

// NpmNative rewrites an install written for pnpm or yarn ("install
// --frozen-lockfile ...") into what npm understands (D-359): npm has no
// --frozen-lockfile (it warns "Unknown cli config" and does not install strictly
// from the lock), its form is `npm ci` when a lock file is there and a plain
// `npm install` when none is. Any other argv, and every other package manager,
// is returned unchanged. exists answers for paths relative to the repository;
// a workspace package's lock file lives in an ancestor directory.
func NpmNative(argv []string, rootDir string, exists func(string) bool) []string {
	if len(argv) < 3 || argv[0] != "npm" || argv[1] != "install" || argv[2] != "--frozen-lockfile" {
		return argv
	}
	sub := "install"
	if npmLockUp(rootDir, exists) {
		sub = "ci"
	}
	return append([]string{"npm", sub}, argv[3:]...)
}

func npmLockUp(dir string, exists func(string) bool) bool {
	if exists == nil {
		return false
	}
	for {
		if exists(join(dir, "package-lock.json")) || exists(join(dir, "npm-shrinkwrap.json")) {
			return true
		}
		if dir == "." || dir == "" || dir == "/" {
			return false
		}
		dir = path.Dir(dir)
	}
}

// BunNative pins `bun install` to the copyfile backend (D-544). bun's default
// backend hardlinks or clonefiles from its cache and falls back to copying only
// for EXDEV and EOPNOTSUPP; on a tmpfs checkout (the RAM disk) it fails with
// "failed copying files from cache to destination". copyfile works on every
// filesystem. Any other argv is returned unchanged.
func BunNative(argv []string) []string {
	if len(argv) < 2 || argv[0] != "bun" || argv[1] != "install" {
		return argv
	}
	for _, a := range argv[2:] {
		if len(a) >= 10 && a[:10] == "--backend=" {
			return argv
		}
	}
	return append(append([]string(nil), argv...), "--backend=copyfile")
}
