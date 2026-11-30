package ops

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/privguard"
)

// The write operations that send free text to GitHub take privguard.Checked
// only (D-126 5): a raw string does not compile.
var (
	_ func(*Ops, context.Context, Call, Repo, NewPR) (PR, error)                                           = (*Ops).PRCreate
	_ func(*Ops, context.Context, Call, Repo, int, privguard.Checked) error                                = (*Ops).PRComment
	_ func(*Ops, context.Context, Call, Repo, int, string, string, privguard.Checked) (MergeResult, error) = (*Ops).PRMerge
)

// Forge side of test:outbound-text-requires-checked (the Telegram side is in
// internal/app): what reaches GitHub in a PR title, body, comment or squash
// message is exactly what the redactor produced, a hit line replaced whole.
func TestForgeWritesAreCheckedText(t *testing.T) {
	ctx := context.Background()
	term := "zq" + "alias"
	red, err := privguard.NewLineRedactor([]string{term})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(text string) privguard.Checked {
		c, n, err := red.Check(text)
		if err != nil || (strings.Contains(text, term) && n != 1) {
			t.Fatalf("Check(%q) = %d lines replaced, %v", text, n, err)
		}
		return c
	}
	if _, _, err := (*privguard.LineRedactor)(nil).Check("x"); err == nil {
		t.Fatal("a nil redactor must not produce Checked text")
	}

	r := newRig(t, false)
	pr := `{"number":7,"state":"open","head":{"ref":"foreman/r1","sha":"abc"},"base":{"ref":"main","sha":"def"}}`
	r.f.routes["POST /repos/acme/widgets/pulls"] = route{status: 201, body: pr}
	r.f.routes["PUT /repos/acme/widgets/pulls/7/merge"] = route{body: `{"sha":"m1","merged":true,"message":"ok"}`}
	r.f.routes["POST /repos/acme/widgets/issues/7/comments"] = route{status: 201, body: `{}`}
	body := "keep this\nthe " + term + " account\nand this"
	if _, err := r.o.PRCreate(ctx, call(), repo(), NewPR{Title: mk("title " + term), Head: "foreman/r1", Base: "main", Body: mk(body)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.o.PRMerge(ctx, call(), repo(), 7, "abc", "squash", mk("Requirement r1\n"+term)); err != nil {
		t.Fatal(err)
	}
	if err := r.o.PRComment(ctx, call(), repo(), 7, mk("comment\n"+term)); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"POST /repos/acme/widgets/pulls", "PUT /repos/acme/widgets/pulls/7/merge", "POST /repos/acme/widgets/issues/7/comments"} {
		got := r.f.bodies[key]
		if got == "" || strings.Contains(got, term) || !strings.Contains(got, strings.TrimSpace(privguard.Placeholder)) {
			t.Errorf("%s body = %s; want the hit line replaced by the placeholder and nothing else lost", key, got)
		}
	}
	if got := r.f.bodies["POST /repos/acme/widgets/pulls"]; !strings.Contains(got, `keep this\n`+privguard.Placeholder+`\nand this`) {
		t.Errorf("PR body = %s; only the hit line may change", got)
	}
}
