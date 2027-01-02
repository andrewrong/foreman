package leaks

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

// test:pr-text-scan-timeout (D-740): a text whose scan is over its limit is not
// sent, and it is no finding: nobody is asked to change it.
func TestPrTextScanTimeout(t *testing.T) {
	t.Parallel()
	terms := filepath.Join(t.TempDir(), "terms.txt")
	testkit.WriteFile(t, terms, "fixtureownerword\n")
	c := Checker{Inner: privguard.TermsChecker{Path: terms}, Scanner: Scanner{Clean: &sync.Map{}}, Limit: time.Nanosecond}
	out, _, err := c.Check("a body nobody has scanned")
	var refused *privguard.Refusal
	if err == nil || errors.As(err, &refused) || out.String() != "" {
		t.Fatalf("sent %q, err %v", out.String(), err)
	}
}
