package toolver

import (
	"reflect"
	"testing"
)

func testTable() map[string]string {
	return map[string]string{"go": "1.27.2", "node": "26.1.0", "pnpm": "11.2.0", "python": "3.15.1"}
}

// test:toolver-compare-declared-only (D-535): only tools the project declares
// are compared; a tool missing from mise.toml is never added; a prefix counts
// as different; backend-prefixed and aliased names map to the table's tool.
func TestToolverCompareDeclaredOnly(t *testing.T) {
	t.Parallel()
	mise := `
[tools]
go = "1.26"
nodejs = "26.1.0"
"npm:pnpm" = { version = "11.1.0" }
bun = "1.3.0"
`
	got, err := Compare([]byte(mise), testTable())
	if err != nil {
		t.Fatal(err)
	}
	want := []Diff{
		{Tool: "go", Key: "go", Have: "1.26", Want: "1.27.2"},
		{Tool: "pnpm", Key: "npm:pnpm", Have: "11.1.0", Want: "11.2.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Compare = %+v\nwant %+v (node equal, python not declared, bun not in the table)", got, want)
	}
}

func TestToolverCompareEqualAndLatest(t *testing.T) {
	t.Parallel()
	got, err := Compare([]byte("[tools]\ngo = \"1.27.2\"\nnode = [\"26.1.0\", \"24\"]\npython = \"latest\"\n"), testTable())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Tool != "node" || got[1].Tool != "python" || got[1].Have != "latest" {
		t.Fatalf("Compare = %+v; want node (second pin differs) and python (latest is different)", got)
	}
	if _, err := Compare([]byte("[tools\n"), testTable()); err == nil {
		t.Fatal("invalid toml must be an error")
	}
	if got, err := Compare([]byte("min_version = \"2024.1\"\n"), testTable()); err != nil || len(got) != 0 {
		t.Fatalf("no [tools] = %+v, %v", got, err)
	}
}
