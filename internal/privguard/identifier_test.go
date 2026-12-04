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
			lost++ // D-286: a word-coverage rule cannot be exact; bounded below
		}
	}
	t.Logf("random strings: old caught %d/%d, new caught %d/%d", oldHit, total, newHit, total)
	if oldHit < total/2 || lost*1000 > total/2 {
		t.Errorf("caught old=%d new=%d lost=%d of %d", oldHit, newHit, lost, total)
	}
}

// D-286: identifiers with acronyms, one-letter words and several short
// number-bearing parts are not secrets; the Scan and Redact seams share the
// pattern table used by the commit scan, the test-plan gate and ask/notify
// redaction.
func TestPrivguardIdentifierShapesNotFlagged(t *testing.T) {
	names := []string{
		"TestForceBackfillCoversIndexRv20FromNov27",
		"TestForceBackfillIndexRv20Rv60Rv120FromNov27",
		"TestHTTPAPIRetriesOn429AndOn503FromNov27",
		"TestBackfillCoversIndexRv20FromNov27OnA3Run",
		"TestBackfillSkipsQ1Q2Q3Q4HolidaysFromNov27X9",
		"test_force_backfill_covers_index_rv20_from_nov27",
		"test_backfill_skips_t1_t2_t3_holidays_before_nov27",
		"def test_force_backfill_index_rv20_rv60_rv120_from_nov27():",
		"func TestForceBackfillIndexRv20Rv60Rv120FromNov27(t *testing.T) {",
		"TestParseISO8601DurationAndRFC3339TimestampV2Ok",
		"internal/store/backfill_test.go:TestForceBackfillCoversIndexRv20FromNov27",
		"TestForceBackfillCoversIndexRv20FromNov27/TestForceBackfillIndexRv20Rv60Rv120FromNov27",
		"Tests: TestForceBackfillCoversIndexRv20FromNov27+TestBackfillSkipsHolidaysBeforeNov27Cutoff.",
	}
	for _, n := range names {
		if got := Scan("x_test.go", []byte(n)); has(got, "long-base64") {
			t.Errorf("%q: identifier flagged as long-base64", n)
		}
		if out := Redact(n); strings.Contains(out, "[redacted:") {
			t.Errorf("%q redacted to %q", n, out)
		}
	}
}

// Measures how often random base62 text of 40-64 characters is mistaken for an
// identifier by the word-coverage rule; the bound is far below one in a
// thousand.
func TestPrivguardIdentifierCoverage(t *testing.T) {
	r := rand.New(rand.NewPCG(286, 2026))
	base := j("ABCDEFGHIJKLM", "NOPQRSTUVWXYZ", "abcdefghijklm", "nopqrstuvwxyz", "0123", "456789")
	const total = 100000
	misjudged := 0
	for i := 0; i < total; i++ {
		b := make([]byte, 40+r.IntN(25))
		for k := range b {
			b[k] = base[r.IntN(len(base))]
		}
		if isIdentifier(string(b)) {
			misjudged++
		}
	}
	t.Logf("random text judged an identifier: %d/%d", misjudged, total)
	if misjudged*2000 > total {
		t.Errorf("misjudged %d of %d", misjudged, total)
	}
}

// Fixed made-up samples (never real tokens) of secret shapes stay flagged.
func TestPrivguardSecretShapesStillFlagged(t *testing.T) {
	secrets := []string{
		j("xK9mP2vQ7rT4wY8z", "A3bC6dE1fG5hJ0nL", "2sU9tV4wX7yZ"),
		j("q7Zr0Xk2Lm9Pv4Tj", "8Nb3Wc6Hd1Ye5Fa7", "Gs2Uo9Ri4Kt"),
		j("eyJhbGciOiJIUzI1", "NiIsInR5cCI6IkpX", "VCJ9", ".", "eyJzdWIiOiIxMjM0", "NTY3ODkwIiwibmFt", "ZSI6IkpvaG4ifQ", ".", "SflKxwRJSMeKKF2Q", "T4fwpMeJf36POk6y", "JV"),
		j("AKIA", "Z7Q3M9X2K5P8R1T4V6W0", "/", "k3Lm9Pq2Xz7Tn4Vb", "8Jc1Wd5Hf6Ga0Ys3", "Ur9Ei2O"),
		j("Zm9vYmFyQmF6UXV4", "MTIzNDU2Nzg5MEFi", "Q2RFZkdIaUprTG1O"),
		j("ghp_", "R7kQ2mX9vL4tP8wZ", "3bN6cD1fG5hJ0sA2", "yU9aB4cD7eF0gH3j"),
		j("Bearer ", "aB3dE5gH7jK9mN1p", "Q3sT5vW7yZ9bC1eF", "3hJ5kM7nP9r"),
	}
	for _, s := range secrets {
		if got := Scan("cfg.yaml", []byte("token: "+s)); len(got) == 0 {
			t.Errorf("secret-shaped %q not flagged", s)
		}
	}
}
