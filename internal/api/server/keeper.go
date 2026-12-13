package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Routes of the keeper's calls (D-136): the keeper is a separate process and
// reaches the owner through foremand.
const (
	KeeperNoticePath       = "/v1/keeper/notice"     // POST KeeperNotice
	KeeperAskPath          = "/v1/keeper/ask"        // POST KeeperAsk
	KeeperAnswerPath       = "/v1/keeper/answer"     // GET ?id=<ask id>
	KeeperCIPath           = "/v1/keeper/ci"         // GET ?repo=<owner/name>&sha=<commit>[&workflows=a,b]
	KeeperLivePath         = "/v1/keeper/live"       // POST KeeperLive -> KeeperLiveReply
	KeeperDeployFailedPath = "/v1/keeper/deployfail" // POST KeeperDeployFailed
)

// KeeperNotice is the body of a notice: plain text for the owner.
type KeeperNotice struct {
	Text string `json:"text"`
}

// KeeperOption is one option of a KeeperAsk.
type KeeperOption struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Effect string `json:"effect"`
}

// KeeperAsk is the structured question of D-134 (category B for a deploy that
// may need a migration).
type KeeperAsk struct {
	ID          string         `json:"id"`
	Category    string         `json:"category"`
	Title       string         `json:"title"`
	Situation   string         `json:"situation"`
	What        string         `json:"what"`
	Changes     string         `json:"changes"`
	Checked     string         `json:"checked"`
	Options     []KeeperOption `json:"options"`
	Recommended string         `json:"recommended"`
}

// KeeperAnswer is the reply to GET KeeperAnswerPath: Option is "" while the ask
// is open. KeeperCI replies with State.
type KeeperAnswer struct {
	Option string `json:"option"`
}

// KeeperLive is a good deploy (D-331): the commit now running and the commits
// it contains (`git rev-list`, newest first, bounded by the keeper).
type KeeperLive struct {
	Repo    string   `json:"repo"`
	Commit  string   `json:"commit"`
	History []string `json:"history"`
}

// KeeperLiveReply names the requirements the deploy made live.
type KeeperLiveReply struct {
	Titles []string `json:"titles"`
}

// KeeperDeployFailed is a service that stays behind its merged target because
// its deploy failed (D-415): the owner windows are told once per Since.
type KeeperDeployFailed struct {
	Service   string    `json:"service"`
	Repo      string    `json:"repo"`
	Reason    string    `json:"reason"`
	Command   string    `json:"command"`
	Since     time.Time `json:"since"`
	Attempts  int       `json:"attempts"`
	Permanent bool      `json:"permanent"`
}

// keeperLiveMax bounds a KeeperLive body: 2000 commit ids and some slack.
const keeperLiveMax = 256 << 10

// KeeperState is the reply to GET KeeperCIPath.
type KeeperState struct {
	State string `json:"state"`
}

// KeeperHooks is what foremand offers the keeper; a nil func answers 501.
type KeeperHooks struct {
	// Notice sends text through the normal notify path.
	Notice func(ctx context.Context, text string) error
	// Ask opens the ask (idempotent by id) and sends it to the owner.
	Ask func(ctx context.Context, a KeeperAsk) error
	// Answer is the chosen option id, "" while open.
	Answer func(ctx context.Context, id string) (string, error)
	// CI is the state of the newest run of each named workflow of the commit
	// (none named: "test"): green, pending, failed or none.
	CI func(ctx context.Context, repo, sha string, workflows []string) (string, error)
	// Live records a good deploy of commit (the commits it contains in
	// history) and answers the titles of the requirements it made live.
	Live func(ctx context.Context, repo, commit string, history []string) ([]string, error)
	// DeployFailed leaves the failure in the main window and the window of the
	// project that owns the repo, once per failure (D-415).
	DeployFailed func(ctx context.Context, f KeeperDeployFailed) error
}

func (s Source) mountKeeper(mux *http.ServeMux) {
	k := s.Keeper
	if k == nil {
		k = &KeeperHooks{}
	}
	reply := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	body := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return false
		}
		return true
	}
	mux.HandleFunc("POST "+KeeperNoticePath, func(w http.ResponseWriter, r *http.Request) {
		var n KeeperNotice
		if k.Notice == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
		} else if body(w, r, &n) {
			reply(w, Reply{Message: "ok"}, k.Notice(r.Context(), n.Text))
		}
	})
	mux.HandleFunc("POST "+KeeperAskPath, func(w http.ResponseWriter, r *http.Request) {
		var a KeeperAsk
		if k.Ask == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
		} else if body(w, r, &a) {
			reply(w, Reply{Message: "ok"}, k.Ask(r.Context(), a))
		}
	})
	mux.HandleFunc("GET "+KeeperAnswerPath, func(w http.ResponseWriter, r *http.Request) {
		if k.Answer == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		opt, err := k.Answer(r.Context(), r.URL.Query().Get("id"))
		reply(w, KeeperAnswer{Option: opt}, err)
	})
	mux.HandleFunc("POST "+KeeperLivePath, func(w http.ResponseWriter, r *http.Request) {
		var l KeeperLive
		if k.Live == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, keeperLiveMax)).Decode(&l); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		titles, err := k.Live(r.Context(), l.Repo, l.Commit, l.History)
		reply(w, KeeperLiveReply{Titles: titles}, err)
	})
	mux.HandleFunc("POST "+KeeperDeployFailedPath, func(w http.ResponseWriter, r *http.Request) {
		var f KeeperDeployFailed
		if k.DeployFailed == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&f); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		reply(w, struct{}{}, k.DeployFailed(r.Context(), f))
	})
	mux.HandleFunc("GET "+KeeperCIPath, func(w http.ResponseWriter, r *http.Request) {
		if k.CI == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		var names []string
		if w := r.URL.Query().Get("workflows"); w != "" {
			names = strings.Split(w, ",")
		}
		st, err := k.CI(r.Context(), r.URL.Query().Get("repo"), r.URL.Query().Get("sha"), names)
		reply(w, KeeperState{State: st}, err)
	})
}
