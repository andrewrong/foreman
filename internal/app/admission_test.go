package app

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func (r *healthRig) acceptance() (out string) {
	r.t.Helper()
	err := r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COALESCE(group_concat(json_extract(spec, '$.outcome[0].ears'), char(10)), '') FROM requirements WHERE json_extract(spec, '$.title') LIKE '整改项目准入标准%'`).Scan(&out)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *healthRig) admissionCount() (n int) {
	r.t.Helper()
	err := r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM requirements WHERE json_extract(spec, '$.title') LIKE '整改项目准入标准%'`).Scan(&n)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

func hygieneTarget(items int) recover.ObTarget {
	var hs []model.HygieneItem
	for i := 1; i <= items; i++ {
		hs = append(hs, model.HygieneItem{Class: "H2", Pkg: fmt.Sprintf("example.test/p%02d", i), Test: "TestNet", Hint: "do not use the network"})
	}
	return recover.ObTarget{Project: "a", Services: []recover.ServiceInfo{{}},
		Langs: func(context.Context, bool) (recover.LangFacts, error) {
			return recover.LangFacts{Hygiene: model.Hygiene{Known: true, Items: hs}}, nil
		}}
}

// test:admission-rectification-requirement-capped (D-323, D-324): one failed
// admission check makes ONE requirement for every item a session can fix,
// grouped by standard item with its hint and the goal within its limit; while
// it is open later checks make no other; after it is dropped or merged the next
// failure creates a new one; owner-only items and S4 never go into it; and it
// is counted apart from the repair requirement of D-321.
func TestAdmissionRectificationRequirementCapped(t *testing.T) {
	r := newHealthRig(t)
	ctx := context.Background()
	r.app.wireRectify(r.clk, r.t.Logf)
	onb := &recover.Onboarding{DB: r.stores.Global, Clock: r.clk}
	tgt := hygieneTarget(3)
	tgt.Rectify = r.app.rectifyFn("a")
	check := func() {
		t.Helper()
		if _, err := onb.Check(ctx, tgt); err != nil {
			t.Fatal(err)
		}
	}

	check()
	check()
	if n := r.admissionCount(); n != 1 {
		t.Fatalf("two checks of one failure made %d rectification requirements, want 1", n)
	}
	goal := r.goals()[0]
	for _, want := range []string{"S2", "S6", "example.test/p01", "do not use the network", "AGENTS.md"} {
		if !strings.Contains(goal, want) {
			t.Errorf("goal lacks %q: %s", want, goal)
		}
	}
	if strings.Contains(goal, "S5") || strings.Contains(goal, "log_path") {
		t.Errorf("owner item S5 went into the requirement: %s", goal)
	}

	// Open requirement: a repair of D-321 is still made, independently.
	r.healthTick("b2b2b2b2b2b2b2b2", manyFailures("x", 1))
	if n := r.admissionCount(); n != 1 || len(r.goals()) != 2 {
		t.Fatalf("repair requirement must not be blocked by the open rectification: admission %d, all goals %d", n, len(r.goals()))
	}

	// Closed: the next failure event creates a new one.
	id := r.query(`SELECT id FROM requirements WHERE json_extract(spec, '$.title') LIKE '整改项目准入标准%'`)
	r.drop(id)
	check()
	if n := r.admissionCount(); n != 2 {
		t.Fatalf("after the first was dropped the next check made %d in all, want 2", n)
	}

	// Many items: the goal stays within 500 runes, the full list is in the acceptance.
	r.drop(r.query(`SELECT id FROM requirements WHERE json_extract(spec, '$.title') LIKE '整改项目准入标准%' ORDER BY id DESC LIMIT 1`))
	tgt = hygieneTarget(60)
	tgt.Rectify = r.app.rectifyFn("a")
	check()
	if n := r.admissionCount(); n != 3 {
		t.Fatalf("third event: %d requirements, want 3", n)
	}
	goal = r.query(`SELECT json_extract(spec, '$.goal') FROM requirements WHERE json_extract(spec, '$.title') LIKE '整改项目准入标准%' ORDER BY id DESC LIMIT 1`)
	if n := len([]rune(goal)); n > 500 || !strings.Contains(goal, "more") {
		t.Errorf("goal is %d runes: %s", n, goal)
	}
	if all := r.query(`SELECT json_extract(spec, '$.outcome[0].ears') FROM requirements WHERE json_extract(spec, '$.title') LIKE '整改项目准入标准%' ORDER BY id DESC LIMIT 1`); !strings.Contains(all, "p60") {
		t.Errorf("the acceptance lacks the last item p60: %s", all)
	}

	// Owner items and S4 alone make nothing.
	r.drop(r.query(`SELECT id FROM requirements WHERE json_extract(spec, '$.title') LIKE '整改项目准入标准%' ORDER BY id DESC LIMIT 1`))
	r.app.rectifyFn("a")(ctx, []model.AdmissionFinding{{Std: "S5", Reason: "x", Owner: true}, {Std: "S4", Reason: "health"}})
	if n := r.admissionCount(); n != 3 {
		t.Errorf("owner and S4 items made a requirement: %d in all", n)
	}
}
