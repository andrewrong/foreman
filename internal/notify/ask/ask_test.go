package ask

import (
	"strings"
	"testing"
	"time"
)

func goodAsk() Ask {
	return Ask{ID: "Q-p-1", HItem: "H5", What: "w", Changes: "c", Checked: "k", Recommended: "resume",
		Options: []Option{{ID: "resume", Label: "resume"}, {ID: "drop", Label: "terminate"}}}
}

func TestAskFormatValidation(t *testing.T) {
	if err := goodAsk().Validate(); err != nil {
		t.Fatalf("good ask refused: %v", err)
	}
	bad := map[string]func(*Ask){
		"one option":      func(a *Ask) { a.Options = a.Options[:1] },
		"four options":    func(a *Ask) { a.Options = append(a.Options, Option{ID: "a", Label: "a"}, Option{ID: "b", Label: "b"}) },
		"no recommended":  func(a *Ask) { a.Recommended = "" },
		"unknown rec":     func(a *Ask) { a.Recommended = "zzz" },
		"empty what":      func(a *Ask) { a.What = " " },
		"empty changes":   func(a *Ask) { a.Changes = "" },
		"empty checked":   func(a *Ask) { a.Checked = "" },
		"duplicate id":    func(a *Ask) { a.Options[1].ID = "resume" },
		"callback length": func(a *Ask) { a.ID = "Q-" + strings.Repeat("x", 60) },
	}
	for name, mut := range bad {
		a := goodAsk()
		a.Options = append([]Option(nil), a.Options...)
		mut(&a)
		if a.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	txt := goodAsk().Text()
	for _, want := range []string{"Q-p-1", "What: w", "Changes: c", "Checked: k", "Recommended: resume"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text lacks %q:\n%s", want, txt)
		}
	}
	id, opt, ok := ParseCallback(CallbackData("Q-p-1", "drop"))
	if !ok || id != "Q-p-1" || opt != "drop" {
		t.Errorf("callback round trip: %q %q %v", id, opt, ok)
	}
}

func TestNotifyQuietWindow(t *testing.T) {
	q, err := ParseQuiet("22:30", "07:00", "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	if !q.Active(time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)) { // 23:00 in Shanghai
		t.Error("23:00 local should be quiet")
	}
	if q.Active(time.Date(2026, 11, 28, 4, 0, 0, 0, time.UTC)) { // 12:00 in Shanghai
		t.Error("12:00 local should not be quiet")
	}
	if q, err := ParseQuiet("", "", ""); err != nil || q.Active(time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("no window must never be active: %v", err)
	}
	for _, c := range [][3]string{{"25:00", "07:00", ""}, {"22:00", "", ""}, {"22:00", "07:00", "Mars/Base"}} {
		if _, err := ParseQuiet(c[0], c[1], c[2]); err == nil {
			t.Errorf("accepted %q", c)
		}
	}
}
