package rehearse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/andrewrong/privguard"
)

// test:rehearsal-privguard-approved-image (D-636): the rehearsal's tree scan
// honours the project's list; without the entry it names path and hash.
func TestRehearsalPrivguardApprovedImage(t *testing.T) {
	body := "GIF89a" + strings.Repeat("\x00", 70<<10)
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	dir := checkoutOf(t, gitRepo(t, map[string]string{"docs/a.gif": body}))
	if st := StrictTree(context.Background(), dir, nil, privguard.ApprovedImage{Path: "docs/a.gif", SHA256: sha}); !st.OK {
		t.Fatalf("approved: %s", st.Detail)
	}
	st := StrictTree(context.Background(), dir, nil)
	if st.OK || !strings.Contains(st.Detail, `path = "docs/a.gif", sha256 = "`+sha+`"`) || !strings.Contains(st.Detail, "批准") {
		t.Fatalf("unapproved: %+v", st)
	}
}
