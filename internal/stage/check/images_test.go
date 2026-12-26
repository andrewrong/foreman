package check

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/privguard"
)

// test:l0-script-honours-approved-images (D-636): the coder's own L0 run takes
// the list in force when the script is written.
func TestL0ScriptHonoursApprovedImages(t *testing.T) {
	body := "GIF89a" + strings.Repeat("\x00", 70<<10)
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	repo, _ := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"d.gif": body})
	out, code, _ := runScript(t, repo, ScriptRequest{Privacy: true})
	if code != 1 || !strings.Contains(out, `path = "d.gif", sha256 = "`+sha+`"`) {
		t.Fatalf("unapproved: exit %d\n%s", code, out)
	}
	list := func() []privguard.ApprovedImage { return []privguard.ApprovedImage{{Path: "d.gif", SHA256: sha}} }
	if out, code, _ = runScript(t, repo, ScriptRequest{Privacy: true, Approved: list}); code != 0 {
		t.Fatalf("approved: exit %d\n%s", code, out)
	}
}
