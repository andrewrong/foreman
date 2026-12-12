package ask

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// An ask message ends with one "你要做的：" line: the one the producer wrote,
// moved to the end, or a generic one that says tapping a button decides (D-381).
func TestOwnerAskSaysWhatDecidingMeans(t *testing.T) {
	a := goodAsk()
	if l := lastLine(a.Text()); !strings.HasPrefix(l, "你要做的：") || !strings.Contains(l, "按钮") {
		t.Errorf("plain ask last line %q", l)
	}
	a.What = "something broke\n你要做的：无需操作（主窗口修复中）"
	txt := a.Text()
	if l := lastLine(txt); l != "你要做的：无需操作（主窗口修复中）" || strings.Count(txt, "你要做的：") != 1 {
		t.Errorf("producer line not moved to the end once:\n%s", txt)
	}

	c := goodAsk()
	c.Category, c.Title = "H5", "需求卡住"
	c.Situation = strings.Repeat("长", 2000) + "\n你要做的：点重试按钮"
	txt = c.Text()
	if l := lastLine(txt); l != "你要做的：点重试按钮" {
		t.Errorf("compact ask last line %q", l)
	}
	if n := utf8.RuneCountInString(txt); n > MaxCompactRunes {
		t.Errorf("compact ask is %d runes, over the %d budget", n, MaxCompactRunes)
	}
	c.Situation = "plain situation"
	if l := lastLine(c.Text()); !strings.HasPrefix(l, "你要做的：") {
		t.Errorf("compact ask without a producer line: %q", l)
	}
}
