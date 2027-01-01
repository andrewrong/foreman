package window

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// tmpDir is /tmp as Seatbelt sees it: the sandbox matches resolved paths, and
// on macOS /tmp is a link.
func tmpDir() string { return resolve("/tmp") }

// ccSocks is where claude sessions put the sockets of cross-session messages;
// the name is claude's own.
func ccSocks() string { return filepath.Join(tmpDir(), "cc-socks") }

func envValue(environ []string, name string) string {
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

type sbpl struct {
	b   strings.Builder
	err error
}

// lit quotes a path for the profile language.
func (s *sbpl) lit(p string) string {
	if strings.ContainsAny(p, "\"\\\n\r") {
		s.err = fmt.Errorf("path %q cannot be written into a sandbox profile", p)
	}
	return `"` + p + `"`
}

func (s *sbpl) subpath(p string) string { return "(subpath " + s.lit(p) + ")" }
func (s *sbpl) literal(p string) string { return "(literal " + s.lit(p) + ")" }

// regex matches paths that start with prefix followed by tail.
func (s *sbpl) regex(prefix, tail string) string {
	s.lit(prefix)
	return `(regex #"^` + regexp.QuoteMeta(prefix) + tail + `")`
}

func (s *sbpl) rule(op string, filters ...string) {
	sep := "\n  "
	if len(filters) == 1 {
		sep = " "
	}
	s.b.WriteString("(" + op + sep + strings.Join(filters, sep) + ")\n")
}

// sockets lets a session send and receive cross-session messages.
func (s *sbpl) sockets() {
	dir := "(subpath " + s.lit(ccSocks()) + ")"
	s.rule("allow file-read* file-write*", dir)
	s.rule("allow network-bind", "(local unix-socket "+dir+")")
	s.rule("allow network-inbound", "(local unix-socket "+dir+")")
	s.rule("allow network-outbound", "(remote unix-socket "+dir+")")
}

// testSockets lets a project's tests talk over unix sockets of their own: in
// the window's temporary directory, and in directories hand-made in /tmp with
// the random number os.MkdirTemp appends. Sockets of other programs there
// (ssh agent, tmux, editors) stay closed.
func (s *sbpl) testSockets(tmp string, roots ...string) {
	// Six digits or more, spelled out: the profile's regex has no counts.
	digits := strings.Repeat("[0-9]", 6) + "+"
	wheres := []string{s.subpath(tmp)}
	for _, base := range roots {
		wheres = append(wheres, strings.Replace(s.regex(base+"/", `[a-z]+`+digits+`(/|$)`), "(regex ", "(path-regex ", 1))
	}
	for _, where := range wheres {
		s.rule("allow network-bind", "(local unix-socket "+where+")")
		s.rule("allow network-inbound", "(local unix-socket "+where+")")
		s.rule("allow network-outbound", "(remote unix-socket "+where+")")
	}
}

// noBrowsers: a browser of /Applications crashes in a sandbox and macOS shows
// the owner a pop-up (D-712); tools/srt-browser-patch.sh adds the same rule.
const noBrowsers = `(deny process-exec* (regex #"^/Applications/(Google Chrome( Canary)?|Chromium|Microsoft Edge|Brave Browser)[.]app/"))`

// reqProfile keeps a requirement window from changing project code and the live
// environment (D-372, D-374). The profile language applies the last matching
// rule, so each allow after a deny is an exception.
func reqProfile(s *sbpl, e Env, m machine, w Window, secrets []string, headless bool) {
	user := resolve(e.UserHome)
	claudeDir := filepath.Join(user, ".claude")
	dir := windowDir(e.Home, w.ID)

	s.rule("deny file-write*", `(subpath "/")`)
	s.b.WriteString(noBrowsers + "\n")
	// Temporary files, claude's own state, the window's own caches, and the
	// usual devices.
	cache, tmp := privateDirs(e, w.ID)
	writable := []string{s.subpath(tmpDir())}
	if root := tmpRoot(e); root != "" {
		writable = append(writable, s.subpath(root)) // D-514: tmp_root is where the private TMPDIR and test dirs are
		s.rule("allow file-read*", s.subpath(root))
	}
	s.rule("allow file-write*", writable...)
	if headless {
		// D-524: headless Chromium registers and looks up its own mach port
		// rendezvous service; nothing else is opened.
		for _, op := range []string{"allow mach-register", "allow mach-lookup"} {
			s.rule(op, `(global-name-regex #"^org\.chromium\.Chromium\.MachPortRendezvousServer\.")`)
		}
	}
	s.rule("allow file-write*",
		`(subpath "/private/var/folders")`,
		`(literal "/dev/null")`, `(literal "/dev/zero")`, `(regex #"^/dev/(tty|fd/|ptmx)")`,
		s.subpath(claudeDir), s.regex(claudeDir+".json", ""),
		s.subpath(filepath.Join(user, "Library", "Caches", "claude-cli-nodejs")), s.subpath(cache),
		s.subpath(filepath.Join(user, ".local", "state", "claude")),
		// D-578: Claude Code saves a refreshed login to the login keychain;
		// securityd does the write, only the keychain files are ours to open.
		s.subpath(filepath.Join(user, "Library", "Keychains")))
	// The caches are under the owner's home, where safehouse allows no reading;
	// tools also stat every directory above them.
	s.rule("allow file-read*", s.subpath(cache))
	var above []string
	for d := filepath.Dir(cache); d != filepath.Dir(d); d = filepath.Dir(d) {
		above = append(above, s.literal(d))
	}
	s.rule("allow file-read-metadata", above...)
	// What in ~/.claude changes how other sessions of the owner behave.
	instructions := []string{s.regex(claudeDir+"/settings", `[^/]*\.json`), s.literal(filepath.Join(claudeDir, "CLAUDE.md"))}
	for _, name := range []string{"hooks", "plugins", "agents", "skills", "commands"} {
		instructions = append(instructions, s.subpath(filepath.Join(claudeDir, name)))
	}
	s.rule("deny file-write*", instructions...)
	// The project and foreman's data stay read-only wherever they are, also
	// under a temporary directory.
	s.rule("deny file-write*", s.subpath(resolve(w.Cwd)), s.subpath(e.Home))
	state := filepath.Join(dir, stateFile)
	s.rule("allow file-write*",
		s.literal(state), s.regex(state, `\.tmp\.[0-9]+(\.[0-9a-f]+)?$`),
		s.literal(filepath.Join(dir, sessionFile)), s.literal(filepath.Join(dir, seenFile)),
		s.subpath(filepath.Join(dir, archiveDir)), s.subpath(filepath.Join(e.Home, "inbox")))
	// D-686: a private directory is closed to every other requirement window,
	// reads included.
	s.rule("deny file-read* file-write*", s.regex(filepath.Join(e.Home, windowsDir)+"/", `[^/]+/`+privateDir+`(/|$)`))
	s.rule("allow file-read* file-write*", s.subpath(filepath.Join(dir, privateDir)))

	creds := []string{s.subpath(filepath.Join(user, ".ssh")), s.subpath(filepath.Join(user, ".config", "gh"))}
	for _, p := range slices.Concat(secrets, m.DenyRead) {
		creds = append(creds, s.subpath(resolve(p)))
	}
	s.rule("deny file-read* file-write*", creds...)

	// Unix sockets: tests, the daemon and other sessions. Nothing else, and in
	// particular not herdr, which would let the window drive other windows.
	made := []string{tmpDir()}
	if root := tmpRoot(e); root != "" {
		made = append(made, root)
	}
	s.testSockets(tmp, made...)
	s.rule("deny network-outbound", "(remote unix-socket "+s.subpath(e.Home)+")")
	s.sockets()
	s.rule("allow network-outbound", "(remote unix-socket (path-literal "+s.lit(e.Socket(e.Home))+"))")
	herdr := []string{"(remote unix-socket " + s.subpath(filepath.Join(user, ".config", "herdr")) + ")"}
	if p := envValue(e.Environ, "HERDR_SOCKET_PATH"); p != "" {
		herdr = append(herdr, "(remote unix-socket (path-literal "+s.lit(resolve(p))+"))")
	}
	s.rule("deny network-outbound", herdr...)
}

// writeProfile writes a requirement window's sandbox profile and returns its
// path. The development window has none (D-373).
func writeProfile(e Env, m machine, w Window) (path, shellDir string, err error) {
	text, shellDir, err := renderProfile(e, m, w)
	if err != nil {
		return "", "", err
	}
	path = filepath.Join(windowDir(e.Home, w.ID), profileFile)
	return path, shellDir, os.WriteFile(path, []byte(text), 0o600)
}

// renderProfile is the profile. With sandbox.headless_shell set (D-524) it also
// allows Chromium's mach rendezvous and returns the browser's directory for the
// read list.
func renderProfile(e Env, m machine, w Window) (text, shellDir string, err error) {
	s := &sbpl{}
	s.b.WriteString(";; generated by `foreman window` for " + w.ID + "; rewritten on every open\n")
	// Without the config the secret directories are unknown: do not open.
	cfg, err := schema.Load(e.Home)
	if err != nil {
		return "", "", fmt.Errorf("读不了配置，无法确定要屏蔽的凭据目录，不打开：%w", err)
	}
	if hs := cfg.Runtime.Sandbox.HeadlessShell; hs != "" {
		shellDir = filepath.Dir(hs)
	}
	reqProfile(s, e, m, w, schema.ProdSecretDirs(cfg.Projects, cfg.Runtime.SecretsDir), shellDir != "")
	if s.err != nil {
		return "", "", s.err
	}
	return s.b.String(), shellDir, nil
}
