package failure

import "testing"

// test:onboarding-go-base-is-of-the-checked-head (D-201): the go verdict of
// OB-13 is the health record of the head being checked under the current
// settings; the record of an older head (a healthy project is re-checked once a
// day) or of other settings is no verdict.
func TestOnboardingGoBaseIsOfTheCheckedHead(t *testing.T) {
	t.Parallel()
	h := &Health{Config: "cfg-1", rec: &HealthRecord{Head: "old", Config: "cfg-1", OK: true}}
	if r, ok := h.RecordAt("old"); !ok || !r.OK {
		t.Fatalf("record of the checked head: %+v, %v", r, ok)
	}
	if r, ok := h.RecordAt("new"); ok {
		t.Errorf("the record of old answered for new: %+v", r)
	}
	h.Config = "cfg-2"
	if r, ok := h.RecordAt("old"); ok {
		t.Errorf("a record under other settings answered: %+v", r)
	}
	if _, ok := (&Health{}).RecordAt("old"); ok {
		t.Error("a never-checked project answered")
	}
}
