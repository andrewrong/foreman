package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/testkit"
)

func keeperSocket(t *testing.T, hooks *server.KeeperHooks) string {
	t.Helper()
	d, err := os.MkdirTemp(testkit.ShortRoot(), "fmk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	if err := os.MkdirAll(filepath.Join(d, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(d)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, server.Source{Keeper: hooks}.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	return server.SocketPath(d)
}

// The keeper reaches the owner through foremand: notices, structured asks
// and their answers, and the CI state of a commit travel over the socket.
func TestKeeperAPIRoundTrip(t *testing.T) {
	var gotText string
	var gotAsk server.KeeperAsk
	hooks := &server.KeeperHooks{
		Notice: func(_ context.Context, text string) error { gotText = text; return nil },
		Ask:    func(_ context.Context, a server.KeeperAsk) error { gotAsk = a; return nil },
		Answer: func(_ context.Context, id string) (string, error) {
			if id == "known" {
				return "deploy", nil
			}
			return "", errors.New("unknown ask")
		},
		CI: func(_ context.Context, repo, sha string, workflows []string) (string, error) {
			return repo + "@" + sha + "#" + strings.Join(workflows, "+"), nil
		},
	}
	sock := keeperSocket(t, hooks)
	ctx := context.Background()
	if err := KeeperNotice(ctx, sock, "服务 a 已回滚"); err != nil || gotText != "服务 a 已回滚" {
		t.Fatalf("notice: %q, %v", gotText, err)
	}
	want := server.KeeperAsk{ID: "q1", Category: "B", Title: "t", Situation: "s", What: "w", Changes: "c", Checked: "k",
		Options: []server.KeeperOption{{ID: "deploy", Label: "部署", Effect: "e"}, {ID: "wait", Label: "等", Effect: "e"}}, Recommended: "wait"}
	if err := KeeperAsk(ctx, sock, want); err != nil || gotAsk.ID != "q1" || len(gotAsk.Options) != 2 || gotAsk.Category != "B" {
		t.Fatalf("ask: %+v, %v", gotAsk, err)
	}
	if got, err := KeeperAnswer(ctx, sock, "known"); err != nil || got != "deploy" {
		t.Fatalf("answer: %q, %v", got, err)
	}
	if _, err := KeeperAnswer(ctx, sock, "other"); err == nil {
		t.Fatal("an unknown ask must be an error")
	}
	if got, err := KeeperCI(ctx, sock, "acme/app", "abc123"); err != nil || got != "acme/app@abc123#" {
		t.Fatalf("ci: %q, %v", got, err)
	}
	if got, err := KeeperCI(ctx, sock, "acme/app", "abc123", "checks", "ci-go"); err != nil || got != "acme/app@abc123#checks+ci-go" {
		t.Fatalf("ci with workflows: %q, %v", got, err)
	}
	// A foremand without the hooks answers 501, not a state.
	bare := keeperSocket(t, nil)
	if _, err := KeeperCI(ctx, bare, "acme/app", "abc"); err == nil {
		t.Fatal("ci without a hook must be refused")
	}
}

func TestKeeperAPIDaemonDown(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "none.sock")
	if err := KeeperNotice(context.Background(), sock, "x"); !errors.Is(err, ErrDaemonDown) {
		t.Fatalf("err = %v, want ErrDaemonDown", err)
	}
}
