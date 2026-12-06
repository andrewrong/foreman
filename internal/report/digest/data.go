package digest

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// timeLayout is the layout of the time columns (the writers use the same).
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

func parseTime(s sql.NullString) time.Time {
	if !s.Valid {
		return time.Time{}
	}
	t, _ := time.Parse(timeLayout, s.String)
	return t
}

func fmtTime(t time.Time) string { return t.UTC().Format(timeLayout) }

// Item is one requirement as the digest lists it.
type Item struct {
	ID, Title string
	Phase     string // derived phase, or "tracking" for a tracking-only project
	Stage     string // "<step state>/<stage>" of the current step, empty when none
	Hold      string
	// Idle is how long nothing happened to the requirement; zero when unknown.
	Idle time.Duration
}

// Wait is something that needs the owner.
type Wait struct {
	ReqID, Ref, Text string
}

// Facts is everything the digest says about one project, read from records.
type Facts struct {
	Project  string
	Tracking bool
	Merged   []Item
	// Live and Unlived replace Merged when the digest tracks going live
	// (D-331 5): what went live yesterday, and what is merged but not live.
	Live, Unlived []Item
	LiveTracked   bool
	Active        []Item
	Waiting       []Wait
	// Held are the requirements waiting for a foreman fix (D-138 2): Text is
	// the defect the session reported.
	Held []Wait
	// DevHolds are the open technical holds (H5, H7) the development session
	// handles; listed so the owner knows (D-144).
	DevHolds []DevHold
	Stalled  []Item
	// Handed are the requirements waiting on a hold of foreman, the owner or
	// parked; Idle runs from the last thing that happened, which is when the
	// hold was entered (D-331 6).
	Handed []Item
	// GitErr is set when the tracked branch could not be read.
	GitErr                  bool
	CostYesterday, CostWeek float64
	RunsYesterday, RunsWeek int
	// ReviewYesterday and ReviewWeek measure the reviewer Runs (D-155): the
	// cache-write tokens are the new content a review had to put into the
	// model's context, which is what the review packet is meant to cut.
	ReviewYesterday, ReviewWeek ReviewStats
}

// ReviewStats sums the reviewer Runs of a period.
type ReviewStats struct {
	Runs       int
	CacheWrite int64 // cache_creation tokens
	Cost       float64
	// ByType splits the reviews by what they reviewed (D-162): a work step
	// ("step"), the pull request ("integrate") or a fix step ("fix").
	ByType map[string]*ReviewStats
}

// AvgCacheWrite is the mean cache-write tokens per review (0 without runs).
func (r ReviewStats) AvgCacheWrite() int64 {
	if r.Runs == 0 {
		return 0
	}
	return r.CacheWrite / int64(r.Runs)
}

func (r *ReviewStats) add(kind string, cacheWrite int64, usd float64) {
	r.Runs++
	r.CacheWrite += cacheWrite
	r.Cost += usd
	if r.ByType == nil {
		r.ByType = map[string]*ReviewStats{}
	}
	t := r.ByType[kind]
	if t == nil {
		t = &ReviewStats{}
		r.ByType[kind] = t
	}
	t.Runs++
	t.CacheWrite += cacheWrite
	t.Cost += usd
}

type reqRow struct {
	item Item
	in   validate.PhaseInput
	seen time.Time
}

// loadFacts reads work.db into per-project facts. now and loc decide
// "yesterday", "today" and "this week"; doneByGit holds, per tracking-only
// project, the requirements whose Req trailer is on the tracked branch.
func (d *Digester) loadFacts(ctx context.Context, now time.Time) (map[string]*Facts, error) {
	loc := d.Loc
	n := now.In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	yesterday := today.AddDate(0, 0, -1)
	week := weekStart(today)
	byProject := map[string]*Facts{}
	get := func(p string) *Facts {
		if p == "" {
			return &Facts{} // an id that is not R-<project>-<n> belongs to no project
		}
		f := byProject[p]
		if f == nil {
			f = &Facts{Project: p, Tracking: d.Tracking[p]}
			byProject[p] = f
		}
		return f
	}
	for _, p := range d.Projects {
		get(p)
	}
	doneByGit := map[string]map[string]time.Time{}
	err := d.Work.Read(ctx, func(tx *sql.Tx) error {
		if err := loadTrackedDone(ctx, tx, doneByGit); err != nil {
			return err
		}
		rows, err := loadRows(ctx, tx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			f := get(model.ProjectOf(r.item.ID))
			if err := d.classify(ctx, tx, f, r, now, yesterday, today, doneByGit[f.Project]); err != nil {
				return err
			}
		}
		if err := mergedYesterday(ctx, tx, get, yesterday, today); err != nil {
			return err
		}
		if err := loadWaits(ctx, tx, get); err != nil {
			return err
		}
		if err := loadDevHolds(ctx, tx, get, loc, now); err != nil {
			return err
		}
		return loadCosts(ctx, tx, get, yesterday, today, week)
	})
	for p, ids := range doneByGit {
		f := get(p)
		for id, at := range ids {
			if !at.Before(yesterday) && at.Before(today) {
				f.Merged = appendMerged(f.Merged, id, d.titleOf(ctx, id))
			}
		}
	}
	if err == nil && d.Live != nil {
		err = d.loadLive(ctx, get, byProject, yesterday, today)
	}
	return byProject, err
}

// loadLive fills the live sections of the projects that req_live tracks.
func (d *Digester) loadLive(ctx context.Context, get func(string) *Facts, all map[string]*Facts, yesterday, today time.Time) error {
	went, err := d.Live.LiveBetween(ctx, yesterday, today)
	if err != nil {
		return err
	}
	pending, err := d.Live.Unlive(ctx)
	if err != nil {
		return err
	}
	for _, f := range all {
		if !f.Tracking {
			f.LiveTracked, f.Merged = true, nil
		}
	}
	for _, q := range went {
		if f := get(q.Project); f.LiveTracked {
			f.Live = append(f.Live, Item{ID: q.ID, Title: q.Title})
		}
	}
	for _, q := range pending {
		if f := get(q.Project); f.LiveTracked {
			f.Unlived = append(f.Unlived, Item{ID: q.ID, Title: q.Title})
		}
	}
	return nil
}

// loadTrackedDone reads the tracked_done table (D-125): requirement id to the
// commit time of its Req trailer, per project.
func loadTrackedDone(ctx context.Context, tx *sql.Tx, into map[string]map[string]time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT req_id, committed_at FROM tracked_done`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return err
		}
		p := model.ProjectOf(id)
		if into[p] == nil {
			into[p] = map[string]time.Time{}
		}
		t, _ := time.Parse(timeLayout, at)
		into[p][id] = t.In(time.UTC)
	}
	return rows.Err()
}

func appendMerged(list []Item, id, title string) []Item {
	for _, it := range list {
		if it.ID == id {
			return list
		}
	}
	return append(list, Item{ID: id, Title: title})
}

func (d *Digester) titleOf(ctx context.Context, id string) string {
	var title string
	_ = d.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(spec, '$.title'), '') FROM requirements WHERE id = ?`, id).Scan(&title)
	})
	return title
}

func weekStart(day time.Time) time.Time {
	return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
}

func loadRows(ctx context.Context, tx *sql.Tx) ([]reqRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.id, COALESCE(json_extract(r.spec, '$.title'), ''), r.priority,
		r.status, r.dropped_reason IS NOT NULL AND r.dropped_reason <> '', r.parked, r.hold,
		EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id),
		NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged'),
		EXISTS (SELECT 1 FROM runs u WHERE u.req_id = r.id AND u.role = 'planner' AND u.status IN ('pending', 'running')),
		(SELECT MAX(x) FROM (SELECT started_at AS x FROM runs WHERE req_id = r.id
			UNION ALL SELECT ended_at FROM runs WHERE req_id = r.id
			UNION ALL SELECT sent_at FROM asks WHERE req_id = r.id)),
		CASE WHEN r.flow = 'blueprint' THEN COALESCE(json_extract(r.bp, '$.state'), 'drafted') END
		FROM requirements r ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	var all []reqRow
	for rows.Next() {
		var x reqRow
		var status, hold, prio string
		var parked bool
		var last, bp sql.NullString
		if err := rows.Scan(&x.item.ID, &x.item.Title, &prio, &status, &x.in.HasDroppedReason, &parked, &hold,
			&x.in.HasPR, &x.in.AllPRsMerged, &x.in.PlannerRunActive, &last, &bp); err != nil {
			_ = rows.Close()
			return nil, err
		}
		x.in.Status, x.in.Parked, x.in.Hold = model.ReqStatus(status), parked, model.Hold(hold)
		x.in.BPState = bp.String
		x.item.Hold = hold
		x.seen = parseTime(last)
		all = append(all, x)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range all {
		steps, cur, err := loadSteps(ctx, tx, all[i].item.ID)
		if err != nil {
			return nil, err
		}
		all[i].in.HasSteps, all[i].in.NonTerminalIntegrate, all[i].in.NonTerminalWork = validate.StepFlags(steps)
		all[i].item.Stage = cur
		all[i].item.Phase = string(validate.DerivedPhase(all[i].in))
	}
	return all, rows.Err()
}

// loadSteps returns the steps and "<state>/<stage>" of the running step, else
// of the first open one.
func loadSteps(ctx context.Context, tx *sql.Tx, reqID string) ([]model.Step, string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT type, state, stage FROM steps WHERE req_id = ? ORDER BY seq`, reqID)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var steps []model.Step
	cur, first := "", ""
	for rows.Next() {
		var s model.Step
		var typ, st, stage string
		if err := rows.Scan(&typ, &st, &stage); err != nil {
			return nil, "", err
		}
		s.Type, s.State, s.Stage = model.StepType(typ), model.StepState(st), model.Stage(stage)
		steps = append(steps, s)
		if st == "done" || st == "dropped" {
			continue
		}
		if st == "running" && cur == "" {
			cur = st + "/" + stage
		}
		if first == "" {
			first = st + "/" + stage
		}
	}
	if cur == "" {
		cur = first
	}
	return steps, cur, rows.Err()
}

// classify puts one requirement into the project's active and stalled lists.
func (d *Digester) classify(ctx context.Context, tx *sql.Tx, f *Facts, r reqRow, now, yesterday, today time.Time, gitDone map[string]time.Time) error {
	switch model.Phase(r.item.Phase) {
	case model.PhaseDone, model.PhaseDropped, model.PhaseDraft, model.PhaseReporting:
		return nil
	}
	it := r.item
	if f.Tracking {
		if _, done := gitDone[it.ID]; done {
			return nil
		}
		it.Phase, it.Stage = "tracking", ""
	}
	since := r.seen
	if since.IsZero() {
		first, err := d.firstSeen(ctx, it.ID, now)
		if err != nil {
			return err
		}
		since = first
	}
	it.Idle = now.Sub(since)
	f.Active = append(f.Active, it)
	switch model.Hold(it.Hold) {
	case model.HoldForeman, model.HoldOwner, model.HoldParked:
		f.Handed = append(f.Handed, it)
	}
	if it.Idle > StallAfter && it.Hold != string(model.HoldOwner) && it.Hold != string(model.HoldParked) && it.Hold != string(model.HoldForeman) {
		f.Stalled = append(f.Stalled, it)
	}
	return nil
}

// mergedYesterday lists the requirements whose merge Run ended yesterday.
func mergedYesterday(ctx context.Context, tx *sql.Tx, get func(string) *Facts, from, to time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT r.id, COALESCE(json_extract(r.spec, '$.title'), '')
		FROM requirements r JOIN pull_requests p ON p.req_id = r.id AND p.state = 'merged'
		WHERE EXISTS (SELECT 1 FROM runs u WHERE u.req_id = r.id AND u.role = 'merge' AND u.outcome = 'ok'
			AND u.ended_at >= ? AND u.ended_at < ?) ORDER BY r.id`, fmtTime(from), fmtTime(to))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.Title); err != nil {
			return err
		}
		f := get(model.ProjectOf(it.ID))
		f.Merged = append(f.Merged, it)
	}
	return rows.Err()
}

// loadWaits lists what waits on the owner: open asks that are not technical
// holds, and owner or parked holds that have no ask.
func loadWaits(ctx context.Context, tx *sql.Tx, get func(string) *Facts) error {
	rows, err := tx.QueryContext(ctx, `SELECT req_id, id || ' ' || h_item, what FROM asks
		WHERE status = 'open' AND h_item NOT IN `+model.DevHoldsSQL()+` ORDER BY sent_at, id`)
	if err != nil {
		return err
	}
	withAsk := map[string]bool{}
	for rows.Next() {
		var w Wait
		if err := rows.Scan(&w.ReqID, &w.Ref, &w.Text); err != nil {
			_ = rows.Close()
			return err
		}
		withAsk[w.ReqID] = true
		f := get(model.ProjectOf(w.ReqID))
		f.Waiting = append(f.Waiting, w)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	hr, err := tx.QueryContext(ctx, `SELECT id, hold FROM requirements r WHERE hold IN ('owner', 'parked')
		AND NOT EXISTS (SELECT 1 FROM asks a WHERE a.req_id = r.id AND a.status = 'open') ORDER BY id`)
	if err != nil {
		return err
	}
	for hr.Next() {
		var w Wait
		if err := hr.Scan(&w.ReqID, &w.Ref); err != nil {
			_ = hr.Close()
			return err
		}
		f := get(model.ProjectOf(w.ReqID))
		f.Waiting = append(f.Waiting, w)
	}
	if err := hr.Close(); err != nil {
		return err
	}
	return loadHeld(ctx, tx, get)
}

// loadHeld lists the requirements on hold=foreman, with the reason the session
// gave: they wait for a foreman fix and cost nothing while they do (D-138 2).
func loadHeld(ctx context.Context, tx *sql.Tx, get func(string) *Facts) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(json_extract(foreman_defect, '$.reason'), '')
		FROM requirements WHERE hold = 'foreman' ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var w Wait
		if err := rows.Scan(&w.ReqID, &w.Text); err != nil {
			return err
		}
		f := get(model.ProjectOf(w.ReqID))
		f.Held = append(f.Held, w)
	}
	return rows.Err()
}

func loadCosts(ctx context.Context, tx *sql.Tx, get func(string) *Facts, yesterday, today, week time.Time) error {
	// kind: what a review reviewed (D-162); a Run without a step counts as a work step.
	rows, err := tx.QueryContext(ctx, `SELECT r.req_id, r.started_at, COALESCE(json_extract(r.usage, '$.cost_usd'), 0),
		r.role, COALESCE(json_extract(r.usage, '$.cache_creation_tokens'), 0),
		CASE COALESCE(s.type, 'build') WHEN 'integrate' THEN 'integrate' WHEN 'fix' THEN 'fix' ELSE 'step' END
		FROM runs r LEFT JOIN steps s ON s.id = r.step_id WHERE r.usage IS NOT NULL AND r.started_at >= ?`, fmtTime(earliest(week, yesterday)))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, at, kind string
		var usd float64
		var role string
		var cacheWrite int64
		if err := rows.Scan(&id, &at, &usd, &role, &cacheWrite, &kind); err != nil {
			return err
		}
		f := get(model.ProjectOf(id))
		if t := parseTime(sql.NullString{String: at, Valid: true}); !t.Before(week) {
			f.CostWeek, f.RunsWeek = f.CostWeek+usd, f.RunsWeek+1
			if role == "reviewer" {
				f.ReviewWeek.add(kind, cacheWrite, usd)
			}
		}
		if t := parseTime(sql.NullString{String: at, Valid: true}); !t.Before(yesterday) && t.Before(today) {
			f.CostYesterday, f.RunsYesterday = f.CostYesterday+usd, f.RunsYesterday+1
			if role == "reviewer" {
				f.ReviewYesterday.add(kind, cacheWrite, usd)
			}
		}
	}
	return rows.Err()
}

func sortedProjects(m map[string]*Facts) []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
