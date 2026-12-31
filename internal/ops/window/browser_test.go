package window

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// execRule returns the profile's one exec deny and its regex.
func execRule(t *testing.T, profile string) (string, *regexp.Regexp) {
	t.Helper()
	m := regexp.MustCompile(`(?m)^\(deny process-exec\* \(regex #"(.*)"\)\)$`).FindAllStringSubmatch(profile, -1)
	if len(m) != 1 {
		t.Fatalf("want one exec deny, got %d:\n%s", len(m), profile)
	}
	return m[0][0], regexp.MustCompile(m[0][1])
}

// test:window-refuses-system-browsers (D-712): a requirement window cannot
// start a browser of /Applications, which would crash in the sandbox and show
// the owner a pop-up; the configured headless shell stays startable.
func TestWindowRefusesSystemBrowsers(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	_, re := execRule(t, r.read(r.prefixed("--append-profile=")))
	for _, app := range []string{"Google Chrome", "Google Chrome Canary", "Chromium", "Microsoft Edge", "Brave Browser"} {
		for _, p := range []string{"/Contents/MacOS/" + app, "/Contents/Frameworks/x.framework/Helpers/y"} {
			if path := "/Applications/" + app + ".app" + p; !re.MatchString(path) {
				t.Errorf("%s can be started", path)
			}
		}
	}
	for _, path := range []string{"/opt/ms-playwright/chromium_headless_shell-1/chrome-headless-shell",
		"/Applications/Xcode.app/Contents/MacOS/Xcode", "/usr/bin/git", "/Applications/Chromiumapp/x"} {
		if re.MatchString(path) {
			t.Errorf("%s is refused", path)
		}
	}
}

// test:window-browser-text (D-712): the ability line and the skill a window is
// given say which browser to use, how, and which one never.
func TestWindowBrowserText(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	shell := r.tool("chrome-headless-shell")
	runtime := filepath.Join(r.home, "config", "runtime.toml")
	r.write(runtime, strings.Replace(r.read(runtime), "[sandbox]\n", "[sandbox]\nheadless_shell = \""+shell+"\"\n", 1))
	prompt, skill := r.launch("p0-req")
	contains(t, "ability line", line(t, prompt, "headless browser"), "headless shell", "never the system Chrome")
	contains(t, "skill", skill, "'"+shell+"' --no-sandbox --disable-gpu --window-size=<W>,<H> --screenshot=",
		"executablePath: '"+shell+"', args: ['--no-sandbox']", "several contexts", "Never start the system Chrome")
}

// test:srt-browser-patch (D-712): a patched srt copy carries the same exec deny
// as a window, adds nothing else, and leaves the original alone.
func TestSrtBrowserPatch(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	rule, _ := execRule(t, r.read(r.prefixed("--append-profile=")))

	dir := resolve(t.TempDir())
	const utils = "@anthropic-ai/sandbox-runtime/dist/sandbox/macos-sandbox-utils.js"
	const orig = "const profile = [\n    '(allow process-exec)',\n    '(allow ipc-posix-shm)',\n];\n"
	src := filepath.Join(dir, "src", "node_modules")
	r.write(filepath.Join(src, ".bin", "srt"), "#!/bin/sh\n")
	r.write(filepath.Join(src, utils), orig)
	script, err := filepath.Abs("../../../tools/srt-browser-patch.sh")
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "out")
	out, err := exec.Command("/bin/sh", script, filepath.Join(src, ".bin", "srt"), dest).CombinedOutput()
	if err != nil {
		t.Fatalf("patch: %v %s", err, out)
	}
	if got, want := strings.TrimSpace(string(out)), filepath.Join(dest, "node_modules", ".bin", "srt"); got != want {
		t.Errorf("prints %q, want %q", got, want)
	}
	want := strings.Replace(orig, "'(allow ipc-posix-shm)'", "'(allow ipc-posix-shm)', '"+rule+"'", 1)
	if got := r.read(filepath.Join(dest, "node_modules", utils)); got != want {
		t.Errorf("patched:\n%s\nwant:\n%s", got, want)
	}
	if got := r.read(filepath.Join(src, utils)); got != orig {
		t.Errorf("original changed:\n%s", got)
	}
	// An srt whose profile changed is refused and leaves no copy.
	r.write(filepath.Join(src, utils), "const profile = [];\n")
	bad := filepath.Join(dir, "bad")
	if out, err := exec.Command("/bin/sh", script, filepath.Join(src, ".bin", "srt"), bad).CombinedOutput(); err == nil {
		t.Errorf("changed srt is patched: %s", out)
	}
	if _, err := os.Stat(bad); err == nil {
		t.Error("a refused patch left a copy")
	}
}
