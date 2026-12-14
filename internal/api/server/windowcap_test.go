package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The window capability route carries a prompt far above the 4 KiB cap of the
// other commands, hands every field to the daemon hook and returns its reply;
// it is 501 until the daemon wires it (D-426).
// test:window-cap-route-carries-large-prompt (D-426)
func TestWindowCapRouteCarriesLargePrompt(t *testing.T) {
	post := func(src Source, c WindowCapCommand) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(c)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", WindowCapPath, strings.NewReader(string(raw)))
		src.Handler().ServeHTTP(rec, req)
		return rec
	}
	big := strings.Repeat("x", 300000)
	var got WindowCapCommand
	src := Source{WindowCap: func(_ context.Context, w, c, a, in string) (string, error) {
		got = WindowCapCommand{Window: w, Capability: c, Arg: a, Input: in}
		return "reply", nil
	}}
	rec := post(src, WindowCapCommand{Window: "w1", Capability: "gemini", Arg: "m", Input: big})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reply"`) {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
	if got.Window != "w1" || got.Capability != "gemini" || got.Arg != "m" || got.Input != big {
		t.Errorf("hook saw window=%q cap=%q arg=%q input=%d bytes", got.Window, got.Capability, got.Arg, len(got.Input))
	}
	if rec := post(Source{}, WindowCapCommand{Window: "w1", Capability: "gemini"}); rec.Code != http.StatusNotImplemented {
		t.Errorf("unwired: status %d, want 501", rec.Code)
	}
	over := post(src, WindowCapCommand{Window: "w1", Capability: "gemini", Input: strings.Repeat("y", 3<<20)})
	if over.Code != http.StatusBadRequest {
		t.Errorf("3 MiB body: status %d, want 400", over.Code)
	}
}
