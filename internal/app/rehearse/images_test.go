package rehearse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/privguard"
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

// test:rehearsal-config-hash-approved-images (D-636): an empty list leaves the
// recorded config hash as before; a changed list changes it.
func TestRehearsalConfigHashApprovedImages(t *testing.T) {
	p := schema.Project{Name: "demo"}
	b, err := json.Marshal(p)
	if err != nil || strings.Contains(string(b), "ApprovedImages") {
		t.Fatalf("empty list is serialized: %v %s", err, b)
	}
	none := ConfigHash(p)
	p.ApprovedImages = []schema.ApprovedImage{}
	if ConfigHash(p) != none {
		t.Error("an empty list changed the hash")
	}
	p.ApprovedImages = []schema.ApprovedImage{{Path: "a.png", SHA256: "1"}}
	one := ConfigHash(p)
	p.ApprovedImages[0].SHA256 = "2"
	if one == none || ConfigHash(p) == one {
		t.Errorf("a changed list kept the hash: %s %s %s", none, one, ConfigHash(p))
	}
}
