package context

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DesignRef is one design file a frontend requirement carries (D-524): Src is
// the stored copy under the foreman home, Path the file of the run directory
// the session reads (a readable path of the workspace, never committed).
type DesignRef struct {
	Name, Note string
	Src, Path  string
}

// WithDesignPaths sets Src (in srcDir) and Path (RunDir/design) of the file.
func WithDesignPaths(runDir, srcDir string, r DesignRef) DesignRef {
	r.Src, r.Path = filepath.Join(srcDir, r.Name), filepath.Join(runDir, "design", r.Name)
	return r
}

// writeDesign copies the stored files to their run directory paths. A file
// missing from the store is skipped: the session says so in its work rather
// than failing to start.
func writeDesign(in []DesignRef) error {
	for _, r := range in {
		b, err := os.ReadFile(r.Src)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(r.Path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(r.Path, b, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// designSection renders the design attachments of the requirement (D-524). The
// coder compares its rendered page with the attached screenshots; the reviewer
// judges the match. Without a configured headless shell neither can render,
// and both are told so instead of claiming a visual match.
func designSection(section func(string, ...string), in Input, reviewer bool) {
	if len(in.Design) == 0 {
		if in.Shell != "" {
			section("Headless browser", shellLines(in.Shell)...)
		}
		return
	}
	var lines []string
	switch {
	case in.Shell == "" && reviewer:
		lines = append(lines, "The requirement attaches its design. Screenshots can be read as images; no headless browser is available here, so the page cannot be rendered. Judge only what the code and the attached source show, and say in your verdict that the visual match was not checked.")
	case in.Shell == "":
		lines = append(lines, "The requirement attaches its design (source and screenshots). A headless browser is not available here, so you cannot render the page: build from the attached source and screenshots, and say in your work that the visual match was not checked. Never claim it matches.")
	case reviewer:
		lines = append(lines, "The requirement attaches its design (source and screenshots). Render the built page yourself and compare it with the attached screenshots; a visible mismatch (layout, spacing, colour, missing element) is a finding, with the screenshot it differs from. Do not rely on the coder's claim.")
	default:
		lines = append(lines, "The requirement attaches its design (source and screenshots). Match it. After building, render the page and compare it with the attached screenshots, and fix visible differences before you finish.")
	}
	for _, r := range in.Design {
		line := "- `" + r.Path + "`"
		if r.Note != "" {
			line += ": " + r.Note
		}
		lines = append(lines, line)
	}
	if in.Shell != "" {
		lines = append(lines, renderRoute(in.RenderScripts)...)
		lines = append(lines, shellLines(in.Shell)...)
		lines = append(lines, "Use the width and height of the attached screenshot, then open $TMPDIR/page.png and compare it with the attachment.")
	}
	section("Design attachments", lines...)
}

// shellLines says how the headless shell runs in a session's sandbox (D-712):
// only single-process works there, and that dies on a second browser context.
func shellLines(shell string) []string {
	return []string{
		fmt.Sprintf("Render with the headless shell, for a page served on 127.0.0.1 or a local file only (external URLs do not load):\n`%s --no-sandbox --single-process --disable-gpu --window-size=<W>,<H> --screenshot=\"$TMPDIR/page.png\" <url>`", shell),
		fmt.Sprintf("Playwright: `chromium.launch({executablePath: '%s', args: ['--no-sandbox', '--single-process']})`, one context per launch (a second context kills it): close the browser and launch again.", shell),
		"Never start the system Chrome or another browser of /Applications (no `channel: 'chrome'`, no `open -a`): it crashes in the sandbox and pops up on the owner's screen.",
	}
}

// renderRoute tells a session that can render how to get a page on screen
// without a backend (D-564): use the route the project already has, and make
// up test data where it has no fixture. The scripts are listed by the program.
func renderRoute(scripts []string) []string {
	out := []string{"To get the page on screen, use the project's own static render or screenshot route (an e2e screenshot script, a fixture injected into a built page) rather than starting a Go service or a database. When the page has no fixture, make up test data of the shape the page reads and inject it the same way. Do not ask for a service or a database to be started."}
	if len(scripts) > 0 {
		out = append(out, "Render scripts found in this checkout (read them to see how fixtures are injected): "+"`"+strings.Join(scripts, "`, `")+"`")
	}
	return out
}
