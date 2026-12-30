package integrate

import (
	"errors"
	"fmt"
	"testing"
)

func TestRememberRange(t *testing.T) {
	t.Parallel()
	d := &Dir{}
	loads := 0
	ask := func(base, head string) {
		t.Helper()
		v, err := d.Remember(base, head, func() (any, error) { loads++; return head, nil })
		if err != nil || v != head {
			t.Fatalf("%s..%s: %v %v", base, head, v, err)
		}
	}
	sha := func(n int) string { return fmt.Sprintf("%040x", n) }
	if _, err := d.Remember(sha(0), sha(1), func() (any, error) { return "half", errors.New("git failed") }); err == nil {
		t.Fatal("no error")
	}
	ask(sha(0), sha(1)) // the failure was not kept
	ask(sha(0), sha(1))
	if loads != 1 {
		t.Errorf("%d loads of one range, want 1", loads)
	}
	for _, name := range []string{"HEAD", sha(1) + "^", "abc123"} {
		loads = 0
		ask(sha(0), name)
		ask(sha(0), name)
		if loads != 2 {
			t.Errorf("%q can move: %d loads, want 2", name, loads)
		}
	}
	for n := 2; n <= memoSize+1; n++ { // one range too many
		ask(sha(0), sha(n))
	}
	loads = 0
	ask(sha(0), sha(2))
	ask(sha(0), sha(memoSize+1))
	if loads != 0 {
		t.Errorf("%d loads of kept ranges", loads)
	}
	ask(sha(0), sha(1))
	if loads != 1 || len(d.memo.vals) != memoSize || len(d.memo.keys) != memoSize {
		t.Errorf("oldest range: %d loads, %d values, %d keys", loads, len(d.memo.vals), len(d.memo.keys))
	}
}
