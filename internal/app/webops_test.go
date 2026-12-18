package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	plstate "github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// opRig is the real App behind the daemon's web-operation routes, on a fake clock.
type opRig struct {
	t *testing.T
	r *healthRig
	h http.Handler
}

func newOpRig(t *testing.T) *opRig {
	t.Helper()
	r := newHealthRig(t)
	r.branch = "h1"
	src := server.Source{Work: r.app.Stores.Work, Clock: r.clk, WebOp: r.app.WebOpHook(r.clk)}
	return &opRig{t: t, r: r, h: src.Handler()}
}

type opAnswer struct {
	code int
	rep  server.WebOpReply
}

func (o *opRig) post(path string, body map[string]any) opAnswer {
	o.t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	o.h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b)))
	var rep server.WebOpReply
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		o.t.Fatalf("%s: %v: %s", path, err, rec.Body)
	}
	return opAnswer{rec.Code, rep}
}

type auditRow struct{ ts, op, target, option, note, source, result, reason string }

func (o *opRig) audit() []auditRow {
	o.t.Helper()
	var out []auditRow
	err := o.r.app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT ts, op, target, option, note, source, result, reason FROM web_audit ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x auditRow
			if err := rows.Scan(&x.ts, &x.op, &x.target, &x.option, &x.note, &x.source, &x.result, &x.reason); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	if err != nil {
		o.t.Fatal(err)
	}
	return out
}

func (o *opRig) handedOff(id string) {
	o.t.Helper()
	ctx := context.Background()
	r := submittedReq(id)
	r.Flow = model.FlowBlueprint
	if err := plstate.InsertRequirement(ctx, o.r.app.Stores.Work, r); err != nil {
		o.t.Fatal(err)
	}
	m := blueprint.New()
	m.State, m.Branch, m.Turns, m.RepairRounds = blueprint.HandedOff, "foreman/"+id, 10, 2
	raw, _ := json.Marshal(m)
	err := o.r.app.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET bp = ? WHERE id = ?`, string(raw), id)
		return err
	})
	if err != nil {
		o.t.Fatal(err)
	}
}

// test:web-op-answer (D-507): POST /v1/ops/answer answers the ask the way the
// CLI does: the requirement leaves hold_cost with the raised cap stored, the
// ask closes, and a web_audit row records op, target, option, owner note and
// the fake clock's time.
func TestWebOpAnswer(t *testing.T) {
	o := newOpRig(t)
	askID, _ := bpAsk(t, o.r.app, o.r.clk, "R-w-1")
	before := costCap(t, o.r.app, "R-w-1")
	got := o.post(server.WebOpPath("answer"), map[string]any{"source": "web", "ask": askID, "option": "raise", "reason": "worth it"})
	if got.code != http.StatusOK || !got.rep.OK || !strings.Contains(got.rep.Message, "已回答") {
		t.Fatalf("answer: %d %+v", got.code, got.rep)
	}
	if st := bpState(t, o.r.app, "R-w-1"); st == "hold_cost" || costCap(t, o.r.app, "R-w-1") <= before {
		t.Errorf("state %q cap %v -> %v: not answered", st, before, costCap(t, o.r.app, "R-w-1"))
	}
	if st, ans := askRow(t, o.r.app, askID); st != "answered" || ans != "raise" {
		t.Errorf("ask %s/%s", st, ans)
	}
	want := auditRow{ts: o.r.clk.Now().UTC().Format(time.RFC3339Nano), op: "answer", target: askID, option: "raise", note: "worth it", source: "web", result: "allowed"}
	if rows := o.audit(); len(rows) != 1 || rows[0] != want {
		t.Fatalf("audit %+v, want %+v", rows, want)
	}
}

// test:web-op-cancel-resume (D-507): cancel (with confirm) ends a requirement
// and releases its ask; resume continues a handed-off requirement and hands the
// owner's reason to the next coder Run as guidance; both are audited.
func TestWebOpCancelResume(t *testing.T) {
	o := newOpRig(t)
	askID, _ := bpAsk(t, o.r.app, o.r.clk, "R-w-2")
	got := o.post(server.WebOpPath("cancel"), map[string]any{"source": "web", "req": "R-w-2", "confirm": true})
	if got.code != http.StatusOK || !got.rep.OK || !strings.Contains(got.rep.Message, "已取消") {
		t.Fatalf("cancel: %d %+v", got.code, got.rep)
	}
	if st := bpState(t, o.r.app, "R-w-2"); st != "dropped" {
		t.Errorf("state %q after cancel", st)
	}
	if st, ans := askRow(t, o.r.app, askID); st != "answered" || ans != "drop" {
		t.Errorf("ask %s/%s after cancel", st, ans)
	}

	o.handedOff("R-w-3")
	got = o.post(server.WebOpPath("resume"), map[string]any{"source": "web", "req": "R-w-3", "reason": "retry with the new spec"})
	if got.code != http.StatusOK || !got.rep.OK || !strings.Contains(got.rep.Message, "已继续") {
		t.Fatalf("resume: %d %+v", got.code, got.rep)
	}
	if st := bpState(t, o.r.app, "R-w-3"); st == "handed_off" {
		t.Errorf("state still handed_off after resume")
	}
	var guidance string
	_ = o.r.app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COALESCE(guidance, '') FROM requirements WHERE id = 'R-w-3'`).Scan(&guidance)
	})
	if guidance != "retry with the new spec" {
		t.Errorf("guidance %q", guidance)
	}
	rows := o.audit()
	if len(rows) != 2 || rows[0].op != "cancel" || rows[0].target != "R-w-2" || rows[0].result != "allowed" ||
		rows[1].op != "resume" || rows[1].target != "R-w-3" || rows[1].note != "retry with the new spec" || rows[1].result != "allowed" {
		t.Fatalf("audit %+v", rows)
	}
}

// test:web-op-refusals (D-507): a wrong state, an unknown id, an option the ask
// does not offer, a cancel without confirm and a missing field are refused with
// a Chinese reason, change nothing and are audited as refused.
func TestWebOpRefusals(t *testing.T) {
	o := newOpRig(t)
	askID, _ := bpAsk(t, o.r.app, o.r.clk, "R-w-4")
	o.handedOff("R-w-5")
	web := func(m map[string]any) map[string]any { m["source"] = "web"; return m }
	cases := []struct {
		name, op string
		body     map[string]any
		reason   string
	}{
		{"bad option", "answer", web(map[string]any{"ask": askID, "option": "bogus"}), "bogus"},
		{"unknown ask", "answer", web(map[string]any{"ask": "Q-none-1", "option": "raise"}), "Q-none-1"},
		{"no option", "answer", web(map[string]any{"ask": askID}), "选项"},
		{"cancel without confirm", "cancel", web(map[string]any{"req": "R-w-4"}), "确认"},
		{"cancel not confirmed", "cancel", web(map[string]any{"req": "R-w-4", "confirm": false}), "确认"},
		{"cancel unknown", "cancel", web(map[string]any{"req": "R-none-9", "confirm": true}), "R-none-9"},
		{"resume wrong state", "resume", web(map[string]any{"req": "R-w-4"}), "不能 continue"},
		{"resume unknown", "resume", web(map[string]any{"req": "R-none-9"}), "R-none-9"},
		{"resume no req", "resume", web(map[string]any{}), "需求"},
	}
	for _, c := range cases {
		got := o.post(server.WebOpPath(c.op), c.body)
		if got.code != http.StatusConflict || got.rep.OK || !strings.Contains(got.rep.Reason, c.reason) {
			t.Errorf("%s: %d %+v, want 409 and a reason with %q", c.name, got.code, got.rep, c.reason)
		}
	}
	if st := bpState(t, o.r.app, "R-w-4"); st != "hold_cost" {
		t.Errorf("a refusal moved R-w-4 to %q", st)
	}
	if st := bpState(t, o.r.app, "R-w-5"); st != "handed_off" {
		t.Errorf("a refusal moved R-w-5 to %q", st)
	}
	if st, _ := askRow(t, o.r.app, askID); st != "open" {
		t.Errorf("a refusal closed the ask: %s", st)
	}
	rows := o.audit()
	if len(rows) != len(cases) {
		t.Fatalf("%d audit rows, want %d: %+v", len(rows), len(cases), rows)
	}
	for _, r := range rows {
		if r.result != "refused" || r.reason == "" || r.source != "web" {
			t.Errorf("audit row %+v: want a refused row with a reason", r)
		}
	}
	rec := httptest.NewRecorder()
	o.h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, server.WebOpPath("bogus"), strings.NewReader(`{"source":"web"}`)))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown operation: %d", rec.Code)
	}
}

// test:web-audit-list (D-507): GET /v1/web-audit returns the newest web_audit
// rows first, bounded, with the target and the result.
func TestWebAuditList(t *testing.T) {
	o := newOpRig(t)
	for i := 0; i < 25; i++ {
		o.r.clk.Advance(time.Second)
		o.post(server.WebOpPath("cancel"), map[string]any{"source": "web", "req": "R-none-1", "confirm": true})
	}
	o.r.clk.Advance(time.Second)
	o.post(server.WebOpPath("resume"), map[string]any{"source": "web", "req": "R-none-2"})
	rec := httptest.NewRecorder()
	o.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, server.WebAuditPath, nil))
	var got server.WebAudit
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	if len(got.Rows) != server.WebAuditLimit {
		t.Fatalf("%d rows, want the newest %d", len(got.Rows), server.WebAuditLimit)
	}
	first := got.Rows[0]
	if first.Op != "resume" || first.Target != "R-none-2" || first.Result != "refused" || first.Source != "web" || first.Reason == "" ||
		first.TS != o.r.clk.Now().UTC().Format(time.RFC3339Nano) {
		t.Errorf("newest row %+v", first)
	}
	if got.Rows[1].Op != "cancel" || got.Rows[1].TS >= first.TS {
		t.Errorf("second row %+v", got.Rows[1])
	}
}
