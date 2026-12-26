package schema

import (
	"strings"
	"testing"
)

const shaA = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"

// test:config-approved-image-loads (D-636): the list loads in file order, and
// none declared is nil.
func TestConfigApprovedImageLoads(t *testing.T) {
	p := loadCI(t, "\n[[approved_image]]\npath = \"docs/diagrams/a.png\"\nsha256 = \""+shaA+"\"\n")
	if len(p.ApprovedImages) != 1 || p.ApprovedImages[0] != (ApprovedImage{Path: "docs/diagrams/a.png", SHA256: shaA}) {
		t.Fatalf("approved = %+v", p.ApprovedImages)
	}
	if p := loadCI(t, ""); p.ApprovedImages != nil {
		t.Fatalf("none declared = %+v", p.ApprovedImages)
	}
}

// test:config-approved-image-malformed (D-636): a malformed entry fails the
// load, never passes silently.
func TestConfigApprovedImageMalformed(t *testing.T) {
	entry := func(path, sha string) string {
		return "\n[[approved_image]]\npath = '" + path + "'\nsha256 = '" + sha + "'\n"
	}
	bad := map[string]string{
		"no path": entry("", shaA), "no sha256": entry("a.png", ""),
		"short sha256": entry("a.png", "abc"), "upper sha256": entry("a.png", strings.ToUpper(shaA)),
		"absolute": entry("/a.png", shaA), "dotdot": entry("../a.png", shaA), "not clean": entry("./a.png", shaA),
		"directory": entry("docs/", shaA), "glob": entry("docs/*.png", shaA), "backslash": entry(`docs\a.png`, shaA),
		"unknown key": entry("a.png", shaA) + "all = true\n",
	}
	for name, body := range bad {
		home := t.TempDir()
		writeOwner(t, home, nil)
		write(t, home, "projects/demo.toml", ciProjectBase+body)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "approved_image") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// test:config-approved-image-applied-live (D-636): a changed list needs no
// restart of the daemon.
func TestConfigApprovedImageAppliedLive(t *testing.T) {
	baked := &Effective{Projects: map[string]Project{"demo": {Name: "demo"}}}
	cur := &Effective{Projects: map[string]Project{"demo": {Name: "demo",
		ApprovedImages: []ApprovedImage{{Path: "a.png", SHA256: shaA}}}}}
	if got := RestartFiles(baked, cur); len(got) != 0 {
		t.Fatalf("restart files = %v", got)
	}
}
