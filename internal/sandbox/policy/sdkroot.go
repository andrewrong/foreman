package policy

import (
	"os"
	"path/filepath"
	"runtime"
)

const (
	cltBin = "/Library/Developer/CommandLineTools/usr/bin"
	cltSDK = "/Library/Developer/CommandLineTools/SDKs/MacOSX.sdk"
)

// DarwinSDKRoot is the macOS SDK directory for the session's SDKROOT (D-366):
// the Command Line Tools SDK, as a real path, when the Command Line Tools cc
// exists (it is the cc the session PATH puts first). That cc is the bare clang
// driver: it has no built-in sysroot, so a C compile (a cargo build script's
// bundled sqlite3, say) fails with "'stdio.h' file not found" unless SDKROOT
// is set, and the xcrun that would otherwise find the SDK cannot write its
// cache inside the sandbox. The directory is under /Library, which the policy
// does not deny. Empty on other systems or when the SDK is not installed.
func DarwinSDKRoot() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	if fi, err := os.Stat(filepath.Join(cltBin, "cc")); err != nil || fi.IsDir() {
		return ""
	}
	real, err := filepath.EvalSymlinks(cltSDK)
	if err != nil {
		return ""
	}
	if fi, err := os.Stat(filepath.Join(real, "usr", "include")); err != nil || !fi.IsDir() {
		return ""
	}
	return real
}
