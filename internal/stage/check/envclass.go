package check

import (
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

// EnvDetailPrefix starts the Detail of an infra event that is an environment-class
// failure (D-105 ①), telling it from a command that could not start or was killed.
const EnvDetailPrefix = "environment: "

// envSignatures are the log fragments of an L0 failure that the sandbox or the
// machine caused rather than the code under test (D-105 ①); kept small on
// purpose, matched case-insensitively over the whole log.
func envSignatures() []string {
	return slices.Concat(sandboxSignatures(), dependencySignatures(), diskSignatures())
}

// diskSignatures are a full disk (D-622): a write or compile that died with
// ENOSPC says nothing about the code, and it taints the whole command, not one
// test, since any test may have been cut short by it. Listed last so that the
// more specific shmget/semget lines (sandbox signatures) win.
func diskSignatures() []string {
	return []string{"no space left on device"}
}

// sandboxSignatures are what the sandbox or the machine refuses to one process:
// judged per failing test when the tests are named (D-354).
func sandboxSignatures() []string {
	return []string{
		// The kernel sandbox refused a file or network operation (EPERM).
		"operation not permitted",
		// A unix socket path over the 104-byte (macOS) limit: TMPDIR too long (D-102).
		"socket path too long",
		// The sandbox proxy refused a host that is not on the allowlist.
		"blocked by network allowlist",
		// SysV shared memory could not be had: no segment left on the host
		// (kern.sysv.shmmni) or shmget refused (D-355).
		"could not create shared memory segment",
		"failed system call was shmget",
		"shmget: no space left on device",
		// SysV semaphores could not be had: kern.sysv.semmni or semmns used up
		// by leaked sets (D-447).
		"could not create semaphores",
		"failed system call was semget",
		"semget: no space left on device",
	}
}

// dependencySignatures are a dependency that was never installed (D-343): Node's
// ERR_MODULE_NOT_FOUND ("Cannot find package 'x'") and Python's ModuleNotFoundError.
func dependencySignatures() []string {
	return []string{"err_module_not_found", "cannot find package '", "modulenotfounderror: no module named"}
}

func isSandboxSignature(sig string) bool { return slices.Contains(sandboxSignatures(), sig) }

// allHaveTests reports whether fails names at least one failing package and
// every one of them has its failing tests parsed.
func allHaveTests(fails []PkgFailure) bool {
	for _, f := range fails {
		if len(f.Tests) == 0 {
			return false
		}
	}
	return len(fails) > 0
}

func isDependencySignature(sig string) bool { return slices.Contains(dependencySignatures(), sig) }

// dialSignature is the signature of a refused or missing service socket.
const dialSignature = "service unreachable (dial)"

// dialDownRE: a database or service that is not there (D-296).
var dialDownRE = regexp.MustCompile(`dial (?:unix|tcp)[^\n]*(?:no such file or directory|connection refused)`)

// toolInstallRE: mise or npm tried to install or fetch a tool and the network
// refused (D-382); the sandbox gives no network for an install.
var toolInstallRE = regexp.MustCompile(`mise (?:error|warn)[^\n]*(?:install|download|error sending request|dns error|timed out)|npm (?:error|err!) (?:code )?(?:enotfound|etimedout|econnreset|eai_again|econnrefused)`)

// EnvSignature returns the first environment signature the log contains, or
// "" when its failure is not environment-class.
func EnvSignature(log string) string { return envSignature(log, os.Stat) }

// envSignature is EnvSignature with the filesystem probe injected: the verdict
// on an "operation not permitted" path asks stat whether its parent exists
// (D-386), so the host filesystem is part of the input; tests pass a fake.
func envSignature(log string, stat func(string) (os.FileInfo, error)) string {
	low := harmlessRE.ReplaceAllString(strings.ToLower(log), "")
	for _, s := range envSignatures() {
		if strings.Contains(low, s) && !(s == epermSignature && onlyProjectPaths(low, stat)) {
			return s
		}
	}
	if dialDownRE.MatchString(low) {
		return dialSignature
	}
	if toolInstallRE.MatchString(low) {
		return "tool install or fetch failed"
	}
	return ""
}

// harmlessRE are warnings a tool prints and goes on from: never the cause of a
// failure (D-694). Go could not write its own cache of a VCS query.
var harmlessRE = regexp.MustCompile(`(?m)^.*go: writing stat cache: .*$`)

const epermSignature = "operation not permitted"

// epermPathRE picks the denied absolute path out of a line that says the
// operation was not permitted.
var epermPathRE = regexp.MustCompile(`(/[^\s:'",]*)`)

// onlyProjectPaths reports whether every "operation not permitted" line of the
// (lower-cased) log names a path the owner could not write outside the sandbox
// either: one directly under the filesystem root (other than /tmp, /var and
// /private) or under a parent that does not exist. Such a refusal is the
// project's own bug (D-386). A line without a path counts as the sandbox's.
func onlyProjectPaths(low string, stat func(string) (os.FileInfo, error)) bool {
	found := false
	for _, line := range strings.Split(low, "\n") {
		if !strings.Contains(line, epermSignature) {
			continue
		}
		m := epermPathRE.FindStringSubmatch(line)
		if m == nil || !unwritablePath(m[1], stat) {
			return false
		}
		found = true
	}
	return found
}

func unwritablePath(p string, stat func(string) (os.FileInfo, error)) bool {
	p = path.Clean(p)
	dir := path.Dir(p)
	if dir == "/" {
		return p != "/" && !slices.Contains([]string{"/tmp", "/var", "/private"}, p)
	}
	_, err := stat(dir)
	return os.IsNotExist(err)
}

// netSignatures are the fragments of one failing test's output that say the
// network, a proxy or a download was unreachable (D-320). They are matched per
// test, not over the whole log, so a package with a real assertion failure
// stays a code failure.
func netSignatures() []string {
	return []string{"unable to connect to", "connection refused", "no such host", "i/o timeout", "dial tcp", "tls: handshake", "tls handshake"}
}

// proxyRefusedRE: the sandbox proxy or an upstream proxy refused the request.
var proxyRefusedRE = regexp.MustCompile(`proxyconnect|proxy[^\n]*\b403\b|\b403\b[^\n]*proxy|proxy[^\n]*(?:blocked|forbidden)`)

// envTestSignature returns the network signature the output of one test
// contains, or "".
func envTestSignature(text string) string {
	low := strings.ToLower(text)
	for _, s := range append(netSignatures(), sandboxSignatures()...) {
		if strings.Contains(low, s) {
			return s
		}
	}
	if proxyRefusedRE.MatchString(low) {
		return "proxy refused"
	}
	return ""
}

// SplitEnvFailures separates the failing tests that only an unreachable
// network explains (D-320) from the others. It returns the failures that
// remain after those tests are taken out (a package left without tests is
// gone; a package that had none to begin with is a real failure) and the
// first network signature seen; sig is "" when no failing test had one, and
// then real is fails itself. real is empty and sig set when every failing
// package had tests and all of them were environment-class.
func SplitEnvFailures(out string, fails []PkgFailure) (real []PkgFailure, sig string) {
	// Output of each top-level failing test, keyed by package and test name.
	byTest := map[string]string{}
	blocks := map[string]string{}
	var cur string
	var pending []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := goFailTest.FindStringSubmatch(line); m != nil {
			cur = m[1]
			pending = append(pending, cur)
			blocks[cur] += line + "\n"
			continue
		}
		if m := goFailPkg.FindStringSubmatch(line); m != nil {
			for _, tn := range pending {
				byTest[m[1]+"\x00"+tn] = blocks[tn]
			}
			pending, cur, blocks = nil, "", map[string]string{}
			continue
		}
		if cur != "" {
			blocks[cur] += line + "\n"
		}
	}
	for _, f := range fails {
		if len(f.Tests) == 0 {
			// No test was parsed for this failing package (build failure,
			// TestMain, panic outside a test): never environment-class.
			real = append(real, f)
			continue
		}
		var keep []string
		for _, tn := range f.Tests {
			if s := envTestSignature(byTest[f.Pkg+"\x00"+tn]); s != "" {
				if sig == "" {
					sig = s
				}
				continue
			}
			keep = append(keep, tn)
		}
		if len(keep) > 0 {
			real = append(real, PkgFailure{Pkg: f.Pkg, Tests: keep})
		}
	}
	if sig == "" {
		return fails, ""
	}
	return real, sig
}
