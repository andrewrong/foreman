package ownerask

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

func TestKeeperAskBookRecordsTheOwnersTap(t *testing.T) {
	t.Parallel()
	b := AskBook{Dir: t.TempDir()}
	a := ask.Ask{ID: "keeper-deploy-svc-r1", HItem: "keeper", Subject: "svc", Category: "B", What: "w", Changes: "c", Checked: "k",
		Options: []ask.Option{{ID: "deploy", Label: "deploy"}, {ID: "wait", Label: "wait"}}, Recommended: "wait"}
	send, err := b.Open(a)
	if err != nil || !send {
		t.Fatalf("first open: send %v, err %v", send, err)
	}
	if err := b.MarkSent(a.ID); err != nil {
		t.Fatal(err)
	}
	if send, err := b.Open(a); err != nil || send {
		t.Fatalf("reopening a sent ask: send %v, err %v", send, err)
	}
	if ans, err := b.Answer(a.ID); err != nil || ans != "" {
		t.Fatalf("answer of an open ask = %q, %v", ans, err)
	}
	if _, err := b.Tap(context.Background(), a.ID, "maybe"); err == nil {
		t.Fatal("a tap on an option the ask does not have was accepted")
	}
	res, err := b.Tap(context.Background(), a.ID, "deploy")
	if err != nil || res.Stale || res.Option != "deploy" {
		t.Fatalf("tap: %+v, %v", res, err)
	}
	if ans, _ := b.Answer(a.ID); ans != "deploy" {
		t.Fatalf("answer = %q", ans)
	}
	if res, err := b.Tap(context.Background(), a.ID, "wait"); err != nil || !res.Stale {
		t.Fatalf("second tap must be stale: %+v, %v", res, err)
	}
	if ans, _ := b.Answer(a.ID); ans != "deploy" {
		t.Fatal("a stale tap changed the answer")
	}
	if _, err := b.Tap(context.Background(), "nope", "deploy"); err == nil || err != ask.ErrUnknownAsk {
		t.Fatalf("unknown id: %v", err)
	}
}
