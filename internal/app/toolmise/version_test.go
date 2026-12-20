package toolmise

import "testing"

// test:tool-same-version (D-560): only plain versions can be the same; a word,
// a ref, a v prefix or an empty string never is, even against itself.
func TestToolSameVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1.27.1", "1.27.1", true},
		{"1.27.1", "1.27.2", false},
		{"1.27", "1.27.0", true}, // compare: a missing trailing number counts as 0
		{"1.27", "1.27.3", false},
		{"latest", "latest", false},
		{"lts", "22.1.0", false},
		{"", "", false},
		{"v1.27.1", "1.27.1", false},
		{"1.27.1-rc1", "1.27.1-rc1", false},
		{" 22.1.0\n", "22.1.0", true},
	} {
		if got := SameVersion(c.a, c.b); got != c.want {
			t.Errorf("SameVersion(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
