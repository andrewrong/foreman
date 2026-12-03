package privguard

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// oldLooksRandom freezes the pre-D-275 heuristic (no identifier check) as the
// baseline the new one must never be weaker than.
func oldLooksRandom(line string, s, e int) bool {
	tok := line[s:e]
	var lower, upper, digit bool
	digits := 0
	for _, c := range tok {
		switch {
		case c >= 'a' && c <= 'z':
			lower = true
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= '0' && c <= '9':
			digit = true
			digits++
		}
	}
	if !(lower && upper && digit) || strings.Count(tok, "/") > 3 {
		return false
	}
	return digits >= 3 && entropy(tok) >= 4.2
}

func TestPrivguardIdentifierNotRandom(t *testing.T) {
	names := []string{
		"TestBudgetCeilingBlocksSecondRetryOnStage2Gate3Final4Review5",
		"TestPlannerRejectsDuplicateRequirement1Draft2Version3Reply4Done",
		"TestOwnerQuotaGuardRejectsStaleBranch2Plan3Draft4",
		"TestDraftInboxKeepsLatestPlanVersion2After3Retry4",
		"func TestSchedulerPicksOldestDraft2ThenNewerDraft3Next4Round5(t *testing.T) {",
		"func TestVeryLongCamelCaseNameThatDescribesBehaviourInDetail1And2And3(t *testing.T)",
	}
	for _, n := range names {
		tok := strings.FieldsFunc(strings.TrimPrefix(n, "func "), func(r rune) bool { return r == '(' || r == ' ' })[0]
		if len(tok) < 40 || entropy(tok) < 4.2 {
			t.Fatalf("sample %q no longer reproduces the fault (len %d entropy %.2f)", tok, len(tok), entropy(tok))
		}
		if got := Scan("x_test.go", []byte(n)); has(got, "long-base64") {
			t.Errorf("%q: identifier flagged as long-base64", n)
		}
	}
}

func TestPrivguardRandomStringsStillCaught(t *testing.T) {
	r := rand.New(rand.NewPCG(278, 2026))
	base := j("ABCDEFGHIJKLM", "NOPQRSTUVWXYZ", "abcdefghijklm", "nopqrstuvwxyz", "0123", "456789")
	alphabets := []string{base, base + "+/", base + "-_"}
	const total = 12000
	oldHit, newHit, lost := 0, 0, 0
	for i := 0; i < total; i++ {
		alpha := alphabets[i%len(alphabets)]
		b := make([]byte, 40+r.IntN(25))
		for k := range b {
			b[k] = alpha[r.IntN(len(alpha))]
		}
		tok := string(b)
		o, n := oldLooksRandom(tok, 0, len(tok)), looksRandom(tok, 0, len(tok))
		if o {
			oldHit++
		}
		if n {
			newHit++
		}
		if o && !n {
			lost++
			if lost <= 3 {
				t.Errorf("newly missed random string %q", tok)
			}
		}
	}
	t.Logf("random strings: old caught %d/%d, new caught %d/%d", oldHit, total, newHit, total)
	if oldHit < total/2 || lost > 0 || newHit < oldHit {
		t.Errorf("caught old=%d new=%d lost=%d of %d", oldHit, newHit, lost, total)
	}
}
