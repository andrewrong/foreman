package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// test:web-ops-composed (D-507): on the composed app (real stores, migrations
// and scheduler) a web cancel that lacks confirm and a resume of an unknown
// requirement are refused with a Chinese reason, and both come back newest
// first from the audit list.
func TestWebOpsComposed(t *testing.T) {
	r := newSyncRig(t)
	src := server.Source{Work: r.a.Stores.Work, Clock: r.clk, WebOp: r.a.WebOpHook(r.clk)}
	h := src.Handler()
	post := func(op, body string) (int, server.WebOpReply) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, server.WebOpPath(op), strings.NewReader(body)))
		var rep server.WebOpReply
		if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
			t.Fatalf("%v: %s", err, rec.Body)
		}
		return rec.Code, rep
	}
	if code, rep := post("cancel", `{"source":"web","req":"R-x-1"}`); code != http.StatusConflict || !strings.Contains(rep.Reason, "确认") {
		t.Fatalf("cancel without confirm: %d %+v", code, rep)
	}
	r.clk.Advance(time.Second)
	if code, rep := post("resume", `{"source":"web","req":"R-x-1"}`); code != http.StatusConflict || !strings.Contains(rep.Reason, "不存在") {
		t.Fatalf("resume of an unknown requirement: %d %+v", code, rep)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, server.WebAuditPath, nil))
	var got server.WebAudit
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Rows) != 2 {
		t.Fatalf("audit: %v %s", err, rec.Body)
	}
	if a, b := got.Rows[0], got.Rows[1]; a.Op != "resume" || a.Target != "R-x-1" || a.Result != "refused" || b.Op != "cancel" || b.Result != "refused" || a.TS <= b.TS {
		t.Fatalf("audit rows %+v", got.Rows)
	}
}
