package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/api/client"
)

// operations is the POST allowlist (D-506): web path to daemon path and the
// body the daemon is sent. The page's own body is never forwarded, so a page
// cannot choose an argument or pose as another source; the daemon audits the
// call with source "web". Adding an operation is a decision, not a prefix.
func operations() map[string]operation {
	return map[string]operation{
		"/api/v1/ops/sync-now": {upstream: "/v1/ops/sync-now", body: `{"source":"web"}`},
		"/api/v1/ops/answer":   {upstream: "/v1/ops/answer", shape: shapeAnswer}, // D-507
		"/api/v1/ops/cancel":   {upstream: "/v1/ops/cancel", shape: shapeCancel},
		"/api/v1/ops/resume":   {upstream: "/v1/ops/resume", shape: shapeResume},
	}
}

// operation is one allowlisted POST: a fixed body, or a shape that validates
// the page's JSON and builds the daemon's body from the fields it may choose.
type operation struct {
	upstream, body string
	shape          func(raw []byte) ([]byte, error)
}

// maxReason bounds the owner's free text, in bytes.
const maxReason = 2000

// fields is every field a page may send to the three operations (D-507).
type fields struct {
	Ask     string `json:"ask"`
	Option  string `json:"option"`
	Req     string `json:"req"`
	Reason  string `json:"reason"`
	Confirm bool   `json:"confirm"`
}

func parseFields(raw []byte) (fields, error) {
	var f fields
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, errors.New("请求内容不是有效的 JSON")
	}
	if len(f.Reason) > maxReason || !utf8.ValidString(f.Reason) {
		return f, errors.New("理由过长或不是有效文本")
	}
	return f, nil
}

// daemonBody is the fixed-shape body: source is always web, empty fields drop.
func daemonBody(v map[string]any) []byte {
	v["source"] = "web"
	b, _ := json.Marshal(v)
	return b
}

func shapeAnswer(raw []byte) ([]byte, error) {
	f, err := parseFields(raw)
	switch {
	case err != nil:
		return nil, err
	case !reqID.MatchString(f.Ask):
		return nil, errors.New("询问编号不合法")
	case !reqID.MatchString(f.Option):
		return nil, errors.New("选项编号不合法")
	}
	v := map[string]any{"ask": f.Ask, "option": f.Option}
	if f.Reason != "" {
		v["reason"] = f.Reason
	}
	return daemonBody(v), nil
}

func shapeCancel(raw []byte) ([]byte, error) {
	f, err := parseFields(raw)
	switch {
	case err != nil:
		return nil, err
	case !reqID.MatchString(f.Req):
		return nil, errors.New("需求编号不合法")
	}
	v := map[string]any{"req": f.Req}
	if f.Confirm {
		v["confirm"] = true
	}
	return daemonBody(v), nil
}

func shapeResume(raw []byte) ([]byte, error) {
	f, err := parseFields(raw)
	switch {
	case err != nil:
		return nil, err
	case !reqID.MatchString(f.Req):
		return nil, errors.New("需求编号不合法")
	}
	v := map[string]any{"req": f.Req}
	if f.Reason != "" {
		v["reason"] = f.Reason
	}
	return daemonBody(v), nil
}

// operate is POST /api/*: only allowlisted operations reach the daemon. The
// daemon answers 200 (done) or 429 (refused, with a reason and a wait); both
// come back with the daemon's body in the envelope, so the page can show them.
func (s *Server) operate(w http.ResponseWriter, r *http.Request) {
	op, ok := operations()[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	send := []byte(op.body)
	if op.shape != nil {
		raw, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
		if rerr == nil {
			send, rerr = op.shape(bytes.TrimSpace(raw))
		}
		if rerr != nil {
			reply(w, http.StatusBadRequest, s.envelope(true, nil, rerr.Error()))
			return
		}
	}
	status, body, err := client.Post(r.Context(), s.o.Socket, op.upstream, send)
	switch {
	case errors.Is(err, client.ErrUnreachable):
		reply(w, http.StatusServiceUnavailable, s.envelope(false, nil, "foremand 未运行"))
	case err != nil:
		reply(w, http.StatusInternalServerError, s.envelope(false, nil, err.Error()))
	case (status != http.StatusOK && status != http.StatusTooManyRequests && status != http.StatusConflict) || !json.Valid(body):
		reply(w, http.StatusBadGateway, s.envelope(true, nil, "daemon answered "+http.StatusText(status)))
	default:
		reply(w, status, s.envelope(true, json.RawMessage(body), ""))
	}
}
