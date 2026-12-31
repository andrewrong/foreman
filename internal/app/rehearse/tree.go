package rehearse

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// StrictTree scans every tracked file of the checkout with the project's own
// allow list (.privguard/allow.yaml) and the owner terms. Any finding fails
// except file-type-not-allowed: a managed project's existing types are its own
// allowlist (D-131).
func StrictTree(ctx context.Context, dir string, terms []string, approved ...privguard.ApprovedImage) Step {
	st := Step{Stage: StageTree, Name: "全树 P1/P2/P3 扫描", Class: ClassProject}
	allow, _ := os.ReadFile(filepath.Join(dir, ".privguard", "allow.yaml"))
	ids, err := privguard.ParseAllowReasons(allow)
	if err != nil {
		st.Detail = "allow.yaml 无法解析：" + err.Error()
		return st
	}
	sc, err := leaks.NewScanner(privguard.Config{Literals: terms, AllowReasons: ids, Approved: approved})
	if err != nil {
		st.Detail, st.Class = err.Error(), ClassForeman
		return st
	}
	c := exec.CommandContext(ctx, "git", "ls-files", "-z")
	c.Dir = dir
	list, err := c.Output()
	if err != nil {
		st.Detail, st.Class = "git ls-files："+err.Error(), ClassForeman
		return st
	}
	var hits []string
	var images []privguard.Finding
	for _, name := range strings.Split(string(list), "\x00") {
		if name == "" {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		for _, f := range sc.Scan(name, body) {
			if f.Kind != "file-type-not-allowed" {
				hits = append(hits, f.String())
				images = append(images, f)
			}
		}
	}
	if len(hits) > 0 {
		st.Detail = fmt.Sprintf("%d 处命中：\n%s", len(hits), strings.Join(append(hits, privguard.OwnerImageNotes(images)...), "\n"))
		return st
	}
	st.OK = true
	return st
}
