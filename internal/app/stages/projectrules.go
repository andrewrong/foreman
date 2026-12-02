package stages

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// contextFileCap is the most of one coder.context_files file put into context.md.
const contextFileCap = 8 << 10

// projectRules renders the files named by coder.context_files (D-224), taken
// from the session repository, one block each. A file over the cap is cut and
// says so with its path; a missing, unreadable or escaping path is skipped with
// a note. Nothing here fails a session.
func projectRules(repo string, files []string) []string {
	var out []string
	for _, f := range files {
		clean := filepath.Clean(filepath.FromSlash(f))
		if repo == "" || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			out = append(out, fmt.Sprintf("(%s: skipped, not a path inside the repository)", f))
			continue
		}
		data, err := os.ReadFile(filepath.Join(repo, clean))
		if err != nil {
			out = append(out, fmt.Sprintf("(%s: skipped, not readable in this checkout)", f))
			continue
		}
		text := string(data)
		if len(text) > contextFileCap {
			text = strings.ToValidUTF8(text[:contextFileCap], "") + fmt.Sprintf("\n... (cut after %d bytes; read the rest at %s)", contextFileCap, f)
		}
		out = append(out, fmt.Sprintf("### %s\n\n```\n%s\n```", f, strings.TrimRight(text, "\n")))
	}
	return out
}
