package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Read-only endpoints behind the web Pipeline page (D-497).
const (
	// RecentPath lists the recently finished requirements.
	RecentPath = "/v1/requirements/recent"
	// RequirementPath answers one requirement with its runs and asks: ?id=<id>.
	RequirementPath = "/v1/requirement"

	recentLimit  = 20
	runLimit     = 200
	runNoteRunes = 600
)

// RunRow is one Run of a requirement's timeline.
type RunRow struct {
	ID        string    `json:"id"`
	Step      string    `json:"step,omitempty"`
	Role      string    `json:"role"`
	Model     string    `json:"model,omitempty"`
	Status    string    `json:"status"`
	Outcome   string    `json:"outcome,omitempty"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	Note      string    `json:"note,omitempty"` // bounded to runNoteRunes
}

// AskRow is one ask of a requirement, open or closed.
type AskRow struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	What     string    `json:"what"`
	Category string    `json:"category,omitempty"`
	Answer   string    `json:"answer,omitempty"`
	SentAt   time.Time `json:"sent_at"`
	Deadline time.Time `json:"deadline"`
}

// RequirementDetail is the answer of RequirementPath.
type RequirementDetail struct {
	Req  Req      `json:"req"`
	Runs []RunRow `json:"runs"`
	Asks []AskRow `json:"asks"`
}

// linkPRs fills PRRef.URL from the project's configured repository; a project
// with no repository keeps the PR without a link.
func (s Source) linkPRs(reqs []Req) {
	if s.Repo == nil {
		return
	}
	for i := range reqs {
		pr := reqs[i].PR
		if pr == nil || pr.Number == 0 {
			continue
		}
		if repo := s.Repo(model.ProjectOf(reqs[i].ID)); repo != "" {
			pr.URL = "https://github.com/" + repo + "/pull/" + strconv.Itoa(pr.Number)
		}
	}
}

func (s Source) mountPipeline(mux *http.ServeMux) {
	serve := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET "+RecentPath, func(w http.ResponseWriter, r *http.Request) {
		var reqs []Req
		err := s.Work.Read(r.Context(), func(tx *sql.Tx) (err error) {
			reqs, err = loadReqsScope(r.Context(), tx, scopeFinished, "")
			return err
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sort.SliceStable(reqs, func(i, j int) bool { return reqs[i].LastEnded.After(reqs[j].LastEnded) })
		if len(reqs) > recentLimit {
			reqs = reqs[:recentLimit]
		}
		s.linkPRs(reqs)
		serve(w, struct {
			Requirements []Req `json:"requirements"`
		}{reqs})
	})
	mux.HandleFunc("GET "+RequirementPath, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, "missing id", http.StatusBadRequest)
			return
		}
		d := RequirementDetail{Runs: []RunRow{}, Asks: []AskRow{}}
		err := s.Work.Read(r.Context(), func(tx *sql.Tx) error {
			reqs, err := loadReqsScope(r.Context(), tx, scopeOne, id)
			if err != nil || len(reqs) == 0 {
				return err
			}
			d.Req = reqs[0]
			if d.Runs, err = loadRunRows(r.Context(), tx, id); err != nil {
				return err
			}
			d.Asks, err = loadAskRows(r.Context(), tx, id)
			return err
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if d.Req.ID == "" {
			http.Error(w, "unknown requirement", http.StatusNotFound)
			return
		}
		one := []Req{d.Req}
		s.linkPRs(one)
		d.Req = one[0]
		serve(w, d)
	})
}

func loadRunRows(ctx context.Context, tx *sql.Tx, id string) ([]RunRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(step_id, ''), role, COALESCE(model, ''), status, COALESCE(outcome, ''),
		started_at, ended_at, COALESCE(note, '') FROM (SELECT * FROM runs WHERE req_id = ? ORDER BY started_at DESC, id DESC LIMIT ?)
		ORDER BY started_at, id`, id, runLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunRow{}
	for rows.Next() {
		var x RunRow
		var started string
		var ended sql.NullString
		if err := rows.Scan(&x.ID, &x.Step, &x.Role, &x.Model, &x.Status, &x.Outcome, &started, &ended, &x.Note); err != nil {
			return nil, err
		}
		x.StartedAt = parseTime(sql.NullString{String: started, Valid: true})
		x.EndedAt = parseTime(ended)
		if r := []rune(x.Note); len(r) > runNoteRunes {
			x.Note = strings.TrimSpace(string(r[:runNoteRunes])) + "…"
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func loadAskRows(ctx context.Context, tx *sql.Tx, id string) ([]AskRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, status, what, COALESCE(category, ''), COALESCE(answer, ''), sent_at, deadline
		FROM asks WHERE req_id = ? ORDER BY sent_at, id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AskRow{}
	for rows.Next() {
		var a AskRow
		var sent, dl string
		if err := rows.Scan(&a.ID, &a.Status, &a.What, &a.Category, &a.Answer, &sent, &dl); err != nil {
			return nil, err
		}
		a.SentAt = parseTime(sql.NullString{String: sent, Valid: true})
		a.Deadline = parseTime(sql.NullString{String: dl, Valid: true})
		out = append(out, a)
	}
	return out, rows.Err()
}
