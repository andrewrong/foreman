package schema

import (
	"slices"
	"testing"
	"time"
)

// TestAskRemindConfigDefault: notify.toml ask_remind_every defaults to 1h, is
// read from the file, and a negative value is refused (D-265).
func TestAskRemindConfigDefault(t *testing.T) {
	if got := Defaults().Notify.AskRemindEvery; time.Duration(got) != time.Hour {
		t.Fatalf("default ask_remind_every %v, want 1h", time.Duration(got))
	}
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, NotifyFile, "ask_remind_every = \"30m\"\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(e.Notify.AskRemindEvery); got != 30*time.Minute {
		t.Fatalf("ask_remind_every %v from the file, want 30m", got)
	}
	write(t, home, NotifyFile, "ask_remind_every = \"-5m\"\n")
	if _, err := Load(home); err == nil {
		t.Fatal("a negative ask_remind_every was accepted")
	}
	write(t, home, NotifyFile, "ask_remind_every = \"0s\"\n")
	if e, err := Load(home); err != nil || e.Notify.AskRemindEvery != 0 {
		t.Fatalf("0s switches the reminders off: %v, %v", e, err)
	}
}

// TestAskRemindConfigLive: the interval is applied while foremand runs, so a
// change to it alone does not ask for a restart; any other notify key does.
func TestAskRemindConfigLive(t *testing.T) {
	baked, cur := Defaults(), Defaults()
	cur.Notify.AskRemindEvery = Duration(2 * time.Hour)
	if got := RestartFiles(baked, cur); len(got) != 0 {
		t.Fatalf("ask_remind_every alone needs a restart of %v", got)
	}
	cur.Notify.ChatID = 42
	if got := RestartFiles(baked, cur); !slices.Equal(got, []string{NotifyFile}) {
		t.Fatalf("a chat_id change reports %v, want [%s]", got, NotifyFile)
	}
}
