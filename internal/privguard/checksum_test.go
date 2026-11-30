package privguard

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"testing"
)

func hexOf(sum []byte) string { return hex.EncodeToString(sum) }

// D-160: the value of a checksum-named key with the length of its algorithm is
// a content checksum, not a leaked identifier.
func TestPrivguardChecksumKeyPasses(t *testing.T) {
	s256 := sha256.Sum256([]byte("fixture"))
	s1 := sha1.Sum([]byte("fixture"))
	h256, h1 := hexOf(s256[:]), hexOf(s1[:])
	lines := []string{
		fmt.Sprintf(`{"path": "page.v2.ok.json", "sha256": %q}`, h256),
		fmt.Sprintf(`    "sha256":"%s",`, h256),
		fmt.Sprintf(`{"name": "a", "content_sha256": "%s"}`, h256),
		fmt.Sprintf(`{"fileSHA256": "%s"}`, h256),
		fmt.Sprintf(`sha1: %s`, h1),
		fmt.Sprintf(`sha1 = "%s" // generated`, h1),
		fmt.Sprintf(`sha256: '%s'  # pinned`, h256),
		fmt.Sprintf(`"SHA256": "%s"`, h256),
	}
	for _, l := range lines {
		if got := Scan("m.json", []byte(l)); len(got) != 0 {
			t.Errorf("%.40q: unexpected findings %v", l, kinds(got))
		}
	}
}

func TestPrivguardChecksumKeyLimits(t *testing.T) {
	s256 := sha256.Sum256([]byte("fixture"))
	s1 := sha1.Sum([]byte("fixture"))
	h256, h1 := hexOf(s256[:]), hexOf(s1[:])
	s512 := sha512.Sum512([]byte("fixture"))
	m5 := md5.Sum([]byte("fixture"))
	h512, h5 := hexOf(s512[:]), hexOf(m5[:])
	cases := []struct{ name, line string }{
		{"md5 key", fmt.Sprintf(`{"md5": "%s"}`, h5)},
		{"sha512 key", fmt.Sprintf(`sha512: "%s"`, h512)},
		{"hash key, 32 hex", fmt.Sprintf(`hash = "%s"`, h5)},
		{"hash key, sha256 length", fmt.Sprintf(`{"hash": "%s"}`, h256)},
		{"digest key", fmt.Sprintf(`digest: %s`, h256)},
		{"digest key, sha1 length", fmt.Sprintf(`"digest": "%s"`, h1)},
		{"checksum key", fmt.Sprintf(`"checksum": "%s"`, h256)},
		{"checksum key, 32 hex", fmt.Sprintf(`checksum: %s`, h5)},
		{"other key", fmt.Sprintf(`{"id": "%s"}`, h256)},
		{"key merely containing sha", fmt.Sprintf(`{"sha": "%s"}`, h256)},
		{"sha256 key, sha1 length", fmt.Sprintf(`{"sha256": "%s"}`, h1)},
		{"sha1 key, sha256 length", fmt.Sprintf(`sha1: %s`, h256)},
		{"sha256 key, longer run", fmt.Sprintf(`{"sha256": "%sab"}`, h256)},
		{"sha256 key, shorter run", fmt.Sprintf(`{"sha256": "%s"}`, h256[:48])},
		{"prose without key form", fmt.Sprintf(`the hash is %s today`, h256)},
		{"prose before key", fmt.Sprintf(`the hash: %s`, h256)},
		{"text after value", fmt.Sprintf(`hash: %s and then some words`, h256)},
		{"two values", fmt.Sprintf(`{"sha256": "%s", "id": "%s"}`, h256, h1)},
		{"value is not the key's", fmt.Sprintf(`"sha256": "x", "owner": "%s"`, h256)},
	}
	for _, c := range cases {
		if got := Scan("m.json", []byte(c.line)); !has(got, "long-hex") {
			t.Errorf("%s: want long-hex, got %v", c.name, kinds(got))
		}
	}
}

// The exemption is for the key's own value only: a second long value on the
// same line is still reported.
func TestPrivguardChecksumDoesNotHideOtherMatch(t *testing.T) {
	s256 := sha256.Sum256([]byte("fixture"))
	s1 := sha1.Sum([]byte("fixture"))
	line := fmt.Sprintf(`{"sha256": "%s", "owner_id": "%s"}`, hexOf(s256[:]), hexOf(s1[:]))
	got := Scan("m.json", []byte(line))
	if !has(got, "long-hex") || len(got) != 1 {
		t.Errorf("findings = %v, want exactly the owner_id value", kinds(got))
	}
}
