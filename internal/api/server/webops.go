package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
)

// WebOpPath is the daemon route of one web write operation (D-507): answer,
// cancel or resume. Each mirrors the CLI command of the same name and runs the
// same App method; internal/web has the three on its fixed allowlist.
func WebOpPath(op string) string { return "/v1/ops/" + op }

// WebAuditPath lists the newest web_audit rows, read-only.
const WebAuditPath = "/v1/web-audit"

// WebAuditLimit is how many rows WebAuditPath returns.
const WebAuditLimit = 20

// WebOpCommand is the body of the three operations (the audit row's source
// is always "web": only the web console reaches these routes). Ask and Option
// belong to answer, Req to cancel and resume, Reason is the owner's optional
// text, Confirm must be true for cancel (destructive).
type WebOpCommand struct {
	Ask     string `json:"ask,omitempty"`
	Option  string `json:"option,omitempty"`
	Req     string `json:"req,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Confirm bool   `json:"confirm,omitempty"`
}

// WebOpReply is the answer: OK with Message, or Reason (Chinese) why not. A
// refusal is HTTP 409 so the page can tell it from a transport fault.
type WebOpReply struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// WebOpHook runs one operation (op is answer, cancel or resume) and audits it.
type WebOpHook func(ctx context.Context, op string, c WebOpCommand) WebOpReply

// WebAuditRow is one audited web write. Result is allowed or refused; Note is
// the owner's text, Reason the refusal reason.
type WebAuditRow struct {
	TS     string `json:"ts"`
	Op     string `json:"op"`
	Target string `json:"target"`
	Option string `json:"option,omitempty"`
	Note   string `json:"note,omitempty"`
	Source string `json:"source"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// WebAudit is the body of WebAuditPath, newest first.
type WebAudit struct {
	Rows []WebAuditRow `json:"rows"`
}

// WebOps are the operation names the daemon serves.
func WebOps() []string { return []string{"answer", "cancel", "resume"} }

func (s Source) mountWebOps(mux *http.ServeMux) {
	for _, op := range WebOps() {
		mux.HandleFunc("POST "+WebOpPath(op), func(w http.ResponseWriter, r *http.Request) {
			if s.WebOp == nil {
				http.Error(w, "not available", http.StatusNotImplemented)
				return
			}
			var c WebOpCommand
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&c); err != nil {
				http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
				return
			}
			rep := s.WebOp(r.Context(), op, c)
			w.Header().Set("Content-Type", "application/json")
			if !rep.OK {
				w.WriteHeader(http.StatusConflict)
			}
			_ = json.NewEncoder(w).Encode(rep)
		})
	}
	mux.HandleFunc("GET "+WebAuditPath, func(w http.ResponseWriter, r *http.Request) {
		if s.Work == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		out := WebAudit{Rows: []WebAuditRow{}}
		err := s.Work.Read(r.Context(), func(tx *sql.Tx) error {
			rows, err := tx.Query(`SELECT ts, op, target, option, note, source, result, reason FROM web_audit ORDER BY ts DESC, id DESC LIMIT ?`, WebAuditLimit)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var x WebAuditRow
				if err := rows.Scan(&x.TS, &x.Op, &x.Target, &x.Option, &x.Note, &x.Source, &x.Result, &x.Reason); err != nil {
					return err
				}
				out.Rows = append(out.Rows, x)
			}
			return rows.Err()
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}
