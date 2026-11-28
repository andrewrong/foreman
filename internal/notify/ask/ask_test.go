package ask

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func goodAsk() Ask {
	return Ask{ID: "Q-p-1", HItem: "H5", What: "w", Changes: "c", Checked: "k", Recommended: "resume",
		Options: []Option{{"resume", "resume"}, {"drop", "terminate"}}}
}

func TestAskFormatValidation(t *testing.T) {
	if err := goodAsk().Validate(); err != nil {
		t.Fatalf("good ask refused: %v", err)
	}
	bad := map[string]func(*Ask){
		"one option":      func(a *Ask) { a.Options = a.Options[:1] },
		"four options":    func(a *Ask) { a.Options = append(a.Options, Option{"a", "a"}, Option{"b", "b"}) },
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

func TestNotifyConfig(t *testing.T) {
	home := t.TempDir()
	if c, err := LoadConfig(home); err != nil || c.ChatID != 0 {
		t.Fatalf("missing file: %+v %v", c, err)
	}
	writeNotify := func(body string) {
		t.Helper()
		if err := writeFile(ConfigPath(home), body); err != nil {
			t.Fatal(err)
		}
	}
	writeNotify("chat_id = 42\nquiet_start = \"22:30\"\nquiet_end = \"07:00\"\ntimezone = \"Asia/Shanghai\"\n")
	c, err := LoadConfig(home)
	if err != nil || c.ChatID != 42 {
		t.Fatalf("good file: %+v %v", c, err)
	}
	q, _ := c.Quiet()
	if !q.Active(time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)) { // 23:00 in Shanghai
		t.Error("23:00 local should be quiet")
	}
	if q.Active(time.Date(2026, 11, 28, 4, 0, 0, 0, time.UTC)) { // 12:00 in Shanghai
		t.Error("12:00 local should not be quiet")
	}
	for _, body := range []string{"chat_id = 1\nbogus = 2\n", "chat_id = 1\nquiet_start = \"25:00\"\nquiet_end = \"07:00\"\n", "chat_id = 1\nquiet_start = \"22:00\"\n"} {
		writeNotify(body)
		if _, err := LoadConfig(home); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
}

func writeFile(path, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(body), 0o600)
}
