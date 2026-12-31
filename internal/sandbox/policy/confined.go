package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
)

// Confined is the sandbox of a program foremand runs on a window's text
// (D-711). Unlike a session's Policy nothing is readable unless named: the
// system, the program, its home and its scratch directory.
type Confined struct {
	Program string // the executable
	Home    string // its HOME, a directory dedicated to it
	Scratch string // an empty directory; Tmp under it is writable
	Hosts   []string
	// OwnerHome and ForemanHome may be neither Home nor inside it.
	OwnerHome, ForemanHome string
}

// confinedReads is what any program needs to start on macOS (measured with agy,
// D-711). /usr/bin is not among them.
func confinedReads() []string {
	return []string{"/System", "/usr/lib", "/usr/share", "/dev", "/private/etc", "/etc", "/private/var/db/timezone"}
}

// ProfileDenies are the profile lines of a confined program: the live loopback
// ports, and the keychain (D-711): with a dedicated HOME there is none to find,
// and asking shows the owner a window. The program then has to keep its login
// in its own home.
func (c Confined) ProfileDenies(ports []int) []string {
	return append(PortDenies(ports),
		`(deny process-exec (with no-report) (literal "/usr/bin/security"))`,
		`(deny mach-lookup (with no-report) (global-name "com.apple.SecurityServer") (global-name "com.apple.securityd.xpc"))`)
}

// Tmp is TMPDIR and the working directory.
func (c Confined) Tmp() string { return filepath.Join(c.Scratch, "tmp") }

// SettingsPath lies outside everything the program can write.
func (c Confined) SettingsPath() string { return filepath.Join(c.Scratch, "srt-settings.json") }

// Resolve replaces the paths by their real ones, which are what the sandbox
// compares, and checks them.
func (c Confined) Resolve() (Confined, error) {
	for name, p := range map[string]*string{"program": &c.Program, "home": &c.Home, "scratch": &c.Scratch} {
		if !filepath.IsAbs(*p) {
			return c, fmt.Errorf("sandbox: %s %q is not an absolute path", name, *p)
		}
		real, err := filepath.EvalSymlinks(*p)
		if err != nil {
			return c, fmt.Errorf("sandbox: %s: %w", name, err)
		}
		*p = real
	}
	for _, p := range []string{c.OwnerHome, c.ForemanHome} {
		if p == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		if within(p, c.Home) {
			return c, errors.New("sandbox: the home holds the owner's or foreman's home; it must be a directory of its own")
		}
	}
	return c, nil
}

// SettingsJSON renders the srt settings.
func (c Confined) SettingsJSON() ([]byte, error) {
	c, err := c.Resolve()
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(srtSettings{
		// The CLI serves itself on loopback; live ports are denied at launch.
		Network: srtNetwork{AllowedDomains: c.Hosts, DeniedDomains: []string{}, AllowUnixSockets: []string{}, AllowLocalBinding: true},
		Filesystem: srtFilesystem{
			DenyRead:   []string{"/"},
			AllowRead:  append(confinedReads(), c.Program, c.Home, c.Tmp()),
			AllowWrite: []string{c.Home, c.Tmp(), "/dev/null"},
			DenyWrite:  []string{},
		},
		Weaker: true, // certificate verification
	}, "", "  ")
}

// Env is the whole environment of the program.
func (c Confined) Env() []string {
	return []string{"HOME=" + c.Home, "TMPDIR=" + c.Tmp(), "CLAUDE_CODE_TMPDIR=" + c.Tmp(), "CLAUDE_TMPDIR=" + c.Tmp(),
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=en_US.UTF-8"}
}
