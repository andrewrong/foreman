package ops

import (
	"context"
	"strings"
	"testing"
)

// OP-16 (D-137 4): the body of an open PR is replaced with a PATCH that
// carries only the body; the PR body is read back by the list and get calls.
func TestForgePRBodyUpdate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, false)
	r.f.routes["PATCH /repos/acme/widgets/pulls/7"] = route{body: `{"number":7,"body":"Contracts: x v1 retired"}`}
	r.f.routes["GET /repos/acme/widgets/pulls/7"] = route{body: `{"number":7,"body":"Contracts: x v1 retired"}`}
	if err := r.o.PRBodyUpdate(ctx, call(), repo(), 7, checked(t, "Contracts: x v1 retired")); err != nil {
		t.Fatal(err)
	}
	sent := r.f.bodies["PATCH /repos/acme/widgets/pulls/7"]
	if !strings.Contains(sent, `"body":"Contracts: x v1 retired"`) || strings.Contains(sent, "state") {
		t.Errorf("patch body = %s", sent)
	}
	if pr, err := r.o.PRGet(ctx, call(), repo(), 7); err != nil || pr.Body != "Contracts: x v1 retired" {
		t.Errorf("PRGet body: %+v %v", pr, err)
	}
}
