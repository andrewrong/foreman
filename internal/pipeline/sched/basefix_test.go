package sched

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// The merge demand of the requirement made for the red base sha carries
// BaseFix (RES-BASE, D-067); an ordinary requirement's does not.
func TestMergeDemandCarriesBaseFixOnlyForBaseFixRequirement(t *testing.T) {
	ctx := context.Background()
	s := costEnv(t)
	st := stepRow{ID: "s1", Stage: "merge", Type: "build"}
	load := func() rows.Req {
		req, err := s.loadReq(ctx, "R-a-1")
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	if s.demand(st, load()).BaseFix {
		t.Fatal("an ordinary requirement's merge must not be exempt from red_base")
	}
	execSQL(t, s, `UPDATE requirements SET base_fix_sha = 'sha1' WHERE id = 'R-a-1'`)
	if !s.demand(st, load()).BaseFix {
		t.Fatal("the base-fix requirement's merge demand must carry BaseFix")
	}
	st.Stage = "code"
	if s.demand(st, load()).BaseFix {
		t.Fatal("only the merge demand is exempt")
	}
}
