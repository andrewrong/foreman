package app

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-098: the owner describes a requirement in Telegram. /new opens a draft,
// each message is a turn with its own intake Run (the model is Sonnet, Opus
// once the draft is size l), the stored draft follows the Run's draft.json and
// its reply reaches the owner; a ready, valid draft comes with [提交] and
// [继续修改], and the tap submits through the inbox's path: for size s the
// single step exists.
func TestIntakeTelegramTurn(t *testing.T) {
	r := newIntakeRig(t)
	r.api.say(r.nextID(), ownerChat, "/new")
	r.waitSent(1)
	if got := r.api.texts()[0]; !strings.Contains(got, owner) {
		t.Fatalf("reply to /new: %q", got)
	}

	r.q.push(partial(model.SizeL), "This looks large. Which module reads the interval?")
	r.write("I want the poll interval to be configurable")
	r.ownerTurns(1)
	r.replied(2)
	if title, size, status := r.stored(); title != "poll interval" || size != "l" || status != "draft" {
		t.Errorf("stored draft: %q size %s status %s", title, size, status)
	}
	if r.api.buttons(1) != nil {
		t.Errorf("an incomplete draft got buttons: %v", r.api.buttons(1))
	}
	if r.count(`SELECT COUNT(*) FROM intake_turns WHERE speaker = 'intake' AND text LIKE 'This looks large%'`) != 1 {
		t.Error("the reply is not stored as an intake turn")
	}

	r.q.push(ready(model.SizeS), "Complete. Submit when you are ready.")
	r.write("the root package")
	r.ownerTurns(2)
	r.replied(3)
	if got := r.api.buttons(2); len(got) != 2 || !strings.HasPrefix(got[0], "[提交]=intake|submit|") || !strings.HasPrefix(got[1], "[继续修改]=intake|more|") {
		t.Fatalf("buttons of the ready reply: %v", got)
	}
	if runs := runsOf(r); len(runs) != 2 || runs[0] != "sonnet/ok/2" || runs[1] != "opus/ok/2" {
		t.Errorf("intake runs %v: want Sonnet for the first turn and Opus once the draft is size l, each with usage", runs)
	}
	if _, _, status := r.stored(); status != "draft" {
		t.Fatalf("the draft was submitted before the owner tapped: %s", status)
	}

	data := strings.SplitN(r.api.buttons(2)[0], "=", 2)[1]
	r.api.tap(r.nextID(), ownerChat, data)
	r.waitEdits(1)
	if _, size, status := r.stored(); status != "submitted" || size != "s" {
		t.Errorf("after [提交]: status %s size %s", status, size)
	}
	if n := r.count(`SELECT COUNT(*) FROM steps WHERE req_id = ?`, owner); n != 0 {
		t.Errorf("the size s requirement has %d steps, want none (blueprint)", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM requirements WHERE id = ? AND flow = 'blueprint'`, owner); n != 1 {
		t.Errorf("the submitted requirement is not a blueprint requirement")
	}
	if e := r.api.editText(0); !strings.Contains(e, "Submitted") || strings.Contains(e, "Not submitted") {
		t.Errorf("message after the tap: %q", e)
	}
}

// D-220, D-260: whatever the size, the owner's submit leaves one blueprint
// requirement with no steps and no planner Run; the long goal of a size l draft
// is not held to the 300 characters of an explicit single_step.
func TestSingleStepForEverySize(t *testing.T) {
	for _, size := range []model.Size{model.SizeM, model.SizeL} {
		t.Run(string(size), func(t *testing.T) {
			r := newIntakeRig(t)
			r.api.say(r.nextID(), ownerChat, "/new")
			r.waitSent(1)
			d := ready(size)
			d.Spec.Goal = strings.Repeat("g", 450)
			r.q.push(d, "Ready.")
			r.write("a bigger thing")
			r.ownerTurns(1)
			r.replied(2)
			r.api.tap(r.nextID(), ownerChat, strings.SplitN(r.api.buttons(1)[0], "=", 2)[1])
			r.waitEdits(1)
			if r.count(`SELECT COUNT(*) FROM requirements WHERE hold = 'none'`) != 1 || r.count(`SELECT COUNT(*) FROM requirements WHERE flow = 'blueprint' AND hold = 'none' AND status = 'submitted'`) != 1 || r.count(`SELECT COUNT(*) FROM steps`) != 0 || r.count(`SELECT COUNT(*) FROM runs WHERE role = 'planner'`) != 0 {
				t.Errorf("size %s: want one submitted blueprint requirement, no steps, no hold, no planner Run", size)
			}
		})
	}
}

// A ready draft that fails the checks gets no [提交]; why it failed is in the
// context of the next turn (D-098 ③).
func TestIntakeValidationFailureReachesNextTurn(t *testing.T) {
	r := newIntakeRig(t)
	r.api.say(r.nextID(), ownerChat, "/new")
	r.waitSent(1)
	bad := ready(model.SizeS)
	bad.SingleStep = nil
	r.q.push(bad, "I think that is it.")
	r.q.push(ready(model.SizeS), "Fixed.")
	r.write("do the thing")
	r.ownerTurns(1)
	r.replied(2)
	if r.api.buttons(1) != nil {
		t.Fatalf("an invalid draft got buttons: %v", r.api.buttons(1))
	}
	r.write("anything else?")
	r.ownerTurns(2)
	r.tick() // starts the second Run; its context.md is in its run directory until the next Tick
	got := r.contextOf()
	if !strings.Contains(got, "Fix this first") || !strings.Contains(got, "single_step: required when size is s") {
		t.Errorf("the second turn is not told why the draft was refused:\n%s", got)
	}
	r.replied(3)
	if got := r.api.buttons(2); len(got) != 2 {
		t.Errorf("the fixed draft should offer the buttons: %v", got)
	}
}

// Messages that arrive while an intake Run is in flight queue up and are
// answered together by the next Run (D-098 ④): one Run at a time per draft.
func TestIntakeQueuedMessagesMerged(t *testing.T) {
	r := newIntakeRig(t)
	r.api.say(r.nextID(), ownerChat, "/new")
	r.waitSent(1)
	r.q.push(partial(model.SizeM), "First answer.")
	r.q.push(partial(model.SizeM), "Second answer, to both.")
	r.write("first message")
	r.ownerTurns(1)
	r.tick() // the first Run starts and its session ends; nothing collects it yet
	r.write("second message")
	r.write("third message")
	r.ownerTurns(3)
	r.replied(2) // the first Run is collected: its reply goes out
	if n := r.count(`SELECT COUNT(*) FROM runs WHERE role = 'intake'`); n > 2 {
		t.Fatalf("%d intake Runs before the merged turn started", n)
	}
	r.until("the second Run started", func() bool { return r.count(`SELECT COUNT(*) FROM runs WHERE role = 'intake'`) == 2 })
	got := r.contextOf()
	for _, want := range []string{"[2] Owner (new: answer this): second message", "[3] Owner (new: answer this): third message"} {
		if !strings.Contains(got, want) {
			t.Errorf("the merged turn lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "[1] Owner (new") {
		t.Error("an answered message is marked as new again")
	}
	r.replied(3)
	if n := r.count(`SELECT COUNT(*) FROM runs WHERE role = 'intake'`); n != 2 {
		t.Errorf("%d intake Runs for three messages, want 2 (the last two merged)", n)
	}
	if got := r.api.texts()[2]; got != "Second answer, to both." {
		t.Errorf("reply to the merged turn: %q", got)
	}
}

// /cancel drops the draft: a Run that has not started is never started, one in
// flight is discarded without a reply, and plain text then has no draft to land in.
func TestIntakeCancel(t *testing.T) {
	r := newIntakeRig(t)
	r.api.say(r.nextID(), ownerChat, "/new")
	r.waitSent(1)
	r.write("first")
	r.ownerTurns(1)
	r.api.say(r.nextID(), ownerChat, "/cancel")
	r.waitSent(2)
	if got := r.api.texts()[1]; !strings.Contains(got, owner) {
		t.Fatalf("reply to /cancel: %q", got)
	}
	r.tick()
	r.tick()
	if n := r.count(`SELECT COUNT(*) FROM runs WHERE role = 'intake' AND status NOT IN ('killed', 'ended')`); n != 0 {
		t.Errorf("%d intake Runs alive for a cancelled draft", n)
	}
	r.write("anyone there?")
	r.waitSent(3)
	if got := r.api.texts()[2]; !strings.Contains(got, "no draft in progress") {
		t.Errorf("plain text without a draft: %q", got)
	}

	// A Run in flight when /cancel arrives is discarded.
	r.api.say(r.nextID(), ownerChat, "/new")
	r.waitSent(4)
	r.q.push(partial(model.SizeM), "this reply must never be sent")
	r.write("second")
	r.waitDB("a second owner turn on the new draft", `SELECT COUNT(*) FROM intake_turns WHERE req_id = 'R-p-2'`, 1)
	r.tick() // the Run starts and its session ends
	r.api.say(r.nextID(), ownerChat, "/cancel")
	r.waitSent(5)
	r.tick()
	r.tick()
	if got := r.api.texts(); len(got) != 5 || strings.Contains(strings.Join(got, "|"), "never be sent") {
		t.Errorf("messages after a cancelled Run: %q", got)
	}
	if n := r.count(`SELECT COUNT(*) FROM runs WHERE role = 'intake' AND status = 'ended'`); n != 1 {
		t.Errorf("the discarded Run did not end (%d ended)", n)
	}
}

// Only the configured chat is heard (D-098 ①): another chat's /new and text
// change nothing and are not answered.
func TestIntakeForeignChatIgnored(t *testing.T) {
	r := newIntakeRig(t)
	r.api.say(r.nextID(), ownerChat+1, "/new")
	r.api.say(r.nextID(), ownerChat+1, "build me something")
	r.api.say(r.nextID(), ownerChat, "/new") // the owner's, handled after both
	r.waitSent(1)
	if n := r.count(`SELECT COUNT(*) FROM intake_drafts`); n != 1 {
		t.Errorf("%d drafts: the foreign chat's /new must not open one", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM intake_turns`); n != 0 {
		t.Errorf("%d turns recorded from a foreign chat", n)
	}
	if got := r.api.texts(); len(got) != 1 {
		t.Errorf("answers sent: %q, want only the reply to the owner's /new", got)
	}
}

// A [提交] tap on an older reply does nothing: the owner wrote again after it.
func TestIntakeStaleSubmitRefused(t *testing.T) {
	r := newIntakeRig(t)
	r.api.say(r.nextID(), ownerChat, "/new")
	r.waitSent(1)
	r.q.push(ready(model.SizeS), "Ready.")
	r.write("go")
	r.ownerTurns(1)
	r.replied(2)
	data := strings.SplitN(r.api.buttons(1)[0], "=", 2)[1]
	r.write("wait, one more thing")
	r.ownerTurns(2)
	r.api.tap(r.nextID(), ownerChat, data)
	r.waitEdits(1)
	if e := r.api.editText(0); !strings.Contains(e, "Not submitted") {
		t.Errorf("message after the stale tap: %q", e)
	}
	if _, _, status := r.stored(); status != "draft" {
		t.Errorf("a stale tap submitted the draft: %s", status)
	}
}

// Message text is the owner's: it never reaches the daemon's log, not even
// when a turn fails.
func TestIntakeLogsHoldNoMessageText(t *testing.T) {
	r := newIntakeRig(t)
	const secret = "MY-PRIVATE-SENTENCE-4711" // gitleaks:allow fake test value
	r.api.say(r.nextID(), ownerChat, "/new")
	r.waitSent(1)
	r.q.push(nil, "no draft.json this time") // a reply without a draft: the failure path
	r.write(secret)
	r.ownerTurns(1)
	r.replied(2)
	r.write("/frobnicate " + secret) // an unknown command
	r.waitSent(3)
	if got := r.logs.String(); strings.Contains(got, secret) || strings.Contains(got, testToken) {
		t.Errorf("the log holds message text or the token:\n%s", got)
	}
}

// D-098 ①: with one project, "/new <text>" is not a project name: the draft
// opens and the text is its first owner turn.
func TestIntakeNewWithText(t *testing.T) {
	r := newIntakeRig(t)
	r.q.push(partial(model.SizeS), "Which package?")
	r.api.say(r.nextID(), ownerChat, "/new calc 包加一个函数，返回两个整数中较大的那个")
	r.ownerTurns(1)
	r.replied(2)
	if r.count(`SELECT COUNT(*) FROM intake_turns WHERE speaker = 'owner' AND text LIKE 'calc 包%'`) != 1 {
		t.Error("the text after /new is not the first owner turn")
	}
}
