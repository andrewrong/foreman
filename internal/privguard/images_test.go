package privguard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

const diagram = "docs/diagrams/a.gif"

// bigImage is an image over the asset cap; mark makes two versions differ.
func bigImage(mark string) string { return "GIF89a" + mark + strings.Repeat("\x00", 70<<10) }

func digest(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func approving(list ...ApprovedImage) func() []ApprovedImage {
	return func() []ApprovedImage { return list }
}

func gateWith(t *testing.T, r *gateRepo, list ...ApprovedImage) error {
	t.Helper()
	return PushGate{TermsPath: filepath.Join(t.TempDir(), "absent"), Approved: approving(list...)}.
		Check(context.Background(), r.dir, "base", "HEAD")
}

// test:privguard-approved-image-passes (D-636): the exact approved version at
// the approved path passes the push gate, and so does a screenshot name; with
// an empty list it is refused as before.
func TestPrivguardApprovedImagePasses(t *testing.T) {
	body := bigImage("v1")
	r := newGateRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit("work", noreplyAddr, map[string]string{diagram: body, "docs/screenshot.gif": "GIF89a\x00"})
	if err := gateWith(t, r, ApprovedImage{diagram, digest(body)}, ApprovedImage{"docs/screenshot.gif", digest("GIF89a\x00")}); err != nil {
		t.Fatalf("approved images refused: %v", err)
	}
	got := describe(refusal(t, gateWith(t, r)))
	for _, want := range []string{diagram, "docs/screenshot.gif"} {
		if !strings.Contains(got, want) || !strings.Contains(got, "forbidden-file") {
			t.Errorf("empty list lacks %s:\n%s", want, got)
		}
	}
}

// test:privguard-approved-image-exact-only (D-636): changed content at the
// approved path, the approved content at another path, and another project's
// list are all refused.
func TestPrivguardApprovedImageExactOnly(t *testing.T) {
	v1, v2 := bigImage("v1"), bigImage("v2")
	entry := ApprovedImage{diagram, digest(v1)}
	for name, c := range map[string]struct {
		path, body string
		list       []ApprovedImage
	}{
		"changed content":       {diagram, v2, []ApprovedImage{entry}},
		"other path":            {"docs/diagrams/b.gif", v1, []ApprovedImage{entry}},
		"another project entry": {diagram, v1, []ApprovedImage{{"assets/logo.gif", digest(v2)}}},
	} {
		r := newGateRepo(t, map[string]string{"a.txt": "a\n"})
		r.commit("work", noreplyAddr, map[string]string{c.path: c.body})
		got := describe(refusal(t, gateWith(t, r, c.list...)))
		if !strings.Contains(got, c.path+"@") || !strings.Contains(got, "forbidden-file") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// test:privguard-approved-image-images-only (D-636): an entry never exempts
// another forbidden type, audio, a file over the file limit, or the text scan
// of an SVG.
func TestPrivguardApprovedImageImagesOnly(t *testing.T) {
	pem := "not a real key\n"
	song := "ID3" + strings.Repeat("\x00", 600<<10)
	huge := bigImage(strings.Repeat("\x00", 1<<20))
	svg := "<svg><!-- see " + "/Us" + "ers/someone/work -->" + strings.Repeat(" ", 70<<10) + "</svg>\n"
	files := map[string]string{"k.pem": pem, "s.mp3": song, "h.gif": huge, "d.svg": svg, ".env.png": bigImage("e")}
	var list []ApprovedImage
	for name, body := range files {
		list = append(list, ApprovedImage{name, digest(body)})
	}
	r := newGateRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit("work", noreplyAddr, files)
	got := describe(refusal(t, gateWith(t, r, list...)))
	for _, want := range []string{"k.pem", "s.mp3", "h.gif", ".env.png", "abs-path"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %s:\n%s", want, got)
		}
	}
	if strings.Count(got, "d.svg") != 1 {
		t.Errorf("approved SVG must be refused for its text only:\n%s", got)
	}
}

// test:privguard-image-refusal-names-hash (D-636): the refusal of an image
// states its path and SHA-256 and that the owner can approve it, once per
// version, and redaction of the report keeps the hash.
func TestPrivguardImageRefusalNamesHash(t *testing.T) {
	body := bigImage("v1")
	r := newGateRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit("work", noreplyAddr, map[string]string{diagram: body})
	r.commit("copy", noreplyAddr, map[string]string{"x.pem": "k\n"})
	rep := Redact(refusal(t, gateWith(t, r)).Report("push refused"))
	line := `path = "` + diagram + `", sha256 = "` + digest(body) + `"`
	if strings.Count(rep, line) != 1 || !strings.Contains(rep, "owner can approve") || !strings.Contains(rep, "[[approved_image]]") {
		t.Fatalf("report lacks the approval line %s:\n%s", line, rep)
	}
	if strings.Contains(rep, `path = "x.pem"`) {
		t.Fatalf("a non-image got an approval line:\n%s", rep)
	}
}

// test:privguard-scan-publication-approved-image (D-636): the history scan of
// `foreman privguard scan` honours the same list.
func TestPrivguardScanPublicationApprovedImage(t *testing.T) {
	body := bigImage("v1")
	r := newGateRepo(t, map[string]string{diagram: body})
	hits, err := ScanPublication(context.Background(), r.dir, nil, ApprovedImage{diagram, digest(body)})
	if err != nil || len(hits) != 0 {
		t.Fatalf("approved: hits %v err %v", hits, err)
	}
	hits, err = ScanPublication(context.Background(), r.dir, nil)
	if err != nil || len(hits) != 1 || hits[0].Image != (ApprovedImage{diagram, digest(body)}) {
		t.Fatalf("unapproved: hits %+v err %v", hits, err)
	}
	if notes := strings.Join(OwnerImageNotes(hits), "\n"); !strings.Contains(notes, digest(body)) || !strings.Contains(notes, "批准") {
		t.Fatalf("owner notes %q", notes)
	}
}
