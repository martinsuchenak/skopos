package watch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// The weekly watch: Mondays from periodHour UTC (before the digest, so its
// proposals are in it), over the calendar week before, for a workspace that
// closed at least minPeriodItems items through the pipeline in it.
const (
	periodHour     = 6
	minPeriodItems = 2
	// maxPeriodItems bounds the items a period record lists (the newest).
	maxPeriodItems = 100
	// periodPast is how many earlier weekly watches a record shows.
	periodPast = 4
)

// period is a watch_periods row.
type period struct {
	item, ws string
	from, to time.Time
}

// periodOf is the period an item carries, or nil for an ordinary item.
func (s *Service) periodOf(ctx context.Context, itemID string) (*period, error) {
	var p period
	var from, to int64
	err := s.db.QueryRowContext(ctx, `SELECT item_id, workspace_id, from_ms, to_ms FROM watch_periods WHERE item_id = ?`, itemID).
		Scan(&p.item, &p.ws, &from, &to)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.from, p.to = time.UnixMilli(from).UTC(), time.UnixMilli(to).UTC()
	return &p, nil
}

// periodItems is the condition on inbox_items i for the items a period
// covers: ordinary items of the workspace closed in it that went through
// the pipeline. Its arguments: workspace, from, to (Unix ms).
const periodItems = `i.kind = '' AND i.workspace_id = ? AND i.status IN ('done', 'discarded')
	AND i.status_since_ms >= ? AND i.status_since_ms < ?
	AND EXISTS (SELECT 1 FROM runs r WHERE r.item_id = i.id AND r.stage NOT IN ('watch', 'second_opinion'))`

// inPeriod reports whether itemID is one of the items p covers.
func (s *Service) inPeriod(ctx context.Context, p *period, itemID string) bool {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM inbox_items i WHERE i.id = ? AND `+periodItems,
		itemID, p.ws, p.from.UnixMilli(), p.to.UnixMilli()).Scan(&one)
	return err == nil
}

// lastWeek is the calendar week (Monday 00:00 UTC to the next) before the
// one now is in.
func lastWeek(now time.Time) (time.Time, time.Time) {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	monday := day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	return monday.AddDate(0, 0, -7), monday
}

// maybePeriods queues the weekly watches that are due: from Monday
// periodHour UTC, for each workspace with period in its watch mode that
// closed enough items last week and has no period watch for it yet. A
// workspace with a watch in flight, or past the day's budget, waits for a
// later sweep (the week stays the same until the next Monday).
func (s *Service) maybePeriods(ctx context.Context) error {
	now := s.now().UTC()
	from, to := lastWeek(now)
	if now.Before(to.Add(periodHour * time.Hour)) {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.workspace_id, COUNT(*) FROM inbox_items i
		WHERE i.kind = '' AND i.status IN ('done', 'discarded') AND i.status_since_ms >= ? AND i.status_since_ms < ?
		  AND EXISTS (SELECT 1 FROM runs r WHERE r.item_id = i.id AND r.stage NOT IN ('watch', 'second_opinion'))
		  AND NOT EXISTS (SELECT 1 FROM watch_periods w WHERE w.workspace_id = i.workspace_id AND w.from_ms = ?)
		GROUP BY i.workspace_id HAVING COUNT(*) >= ? ORDER BY i.workspace_id`,
		from.UnixMilli(), to.UnixMilli(), from.UnixMilli(), minPeriodItems)
	if err != nil {
		return err
	}
	var wss []string
	for rows.Next() {
		var ws string
		var n int
		if err := rows.Scan(&ws, &n); err != nil {
			_ = rows.Close()
			return err
		}
		wss = append(wss, ws)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, ws := range wss {
		set, runner, err := s.settings.Watch(ctx, ws)
		if err != nil {
			slog.Warn("watch: reading the workspace's settings failed", "workspace", ws, "err", err)
			continue
		}
		if !set.OnPeriod() || runner == "" {
			continue
		}
		active, spent, err := s.today(ctx, ws)
		if err != nil {
			return err
		}
		if active || spent >= set.Budget() {
			continue
		}
		if _, err := s.startPeriod(ctx, ws, from, to, runner, audit.ViaSystem, "the week of "+from.Format("2006-01-02")); err != nil &&
			!errors.Is(err, ErrConflict) {
			slog.Warn("watch: starting the weekly watch failed", "workspace", ws, "err", err)
		}
	}
	return nil
}

// RunPeriod queues a watch over the items a workspace closed in the last
// seven days, by hand (approver). The mode and the day's budget do not
// apply; runner "" = the workspace's.
func (s *Service) RunPeriod(ctx context.Context, ws, runner, via string) (*runs.Run, error) {
	ws = strings.TrimSpace(ws)
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	runner = strings.TrimSpace(runner)
	if runner == "" {
		var err error
		if _, runner, err = s.settings.Watch(ctx, ws); err != nil {
			return nil, err
		}
	}
	if runner == "" {
		return nil, fmt.Errorf("%w: no runner for the watch: name one, or set watch.runner or a review runner", ErrInvalidInput)
	}
	to := s.now().UTC().Truncate(time.Minute)
	from := to.Add(-7 * 24 * time.Hour)
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbox_items i WHERE `+periodItems, ws, from.UnixMilli(), to.UnixMilli()).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("%w: the workspace closed no item through the pipeline in the last seven days", ErrInvalidInput)
	}
	return s.startPeriod(ctx, ws, from, to, runner, via, "the last seven days")
}

// startPeriod creates the period's hidden item and its row in one
// transaction (a second server or sweep loses on the unique start), then
// queues the watch. A refused queue is recorded as the period's skip;
// anything else removes the item, so a later sweep tries again.
func (s *Service) startPeriod(ctx context.Context, ws string, from, to time.Time, runner, via, what string) (*runs.Run, error) {
	now := s.now()
	item := ids.New()
	title := "Watcher: " + what
	content := fmt.Sprintf("The watcher's look at the items this workspace closed from %s to %s (UTC).",
		from.Format("2006-01-02 15:04"), to.Format("2006-01-02 15:04"))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO inbox_items (id, workspace_id, title, content, status, author_agent_id, kind, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'done', 'watcher', ?, ?, ?)`, item, ws, title, content, inbox.KindPeriod, dbtime.Format(now), dbtime.Format(now)); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO watch_periods (item_id, workspace_id, from_ms, to_ms, created_ms) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id, from_ms) DO NOTHING`, item, ws, from.UnixMilli(), to.UnixMilli(), now.UnixMilli())
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if k, _ := res.RowsAffected(); k == 0 {
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: a watch of this period was started already", ErrConflict)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	run, err := s.runs.Queue(ctx, runs.QueueInput{WorkspaceID: ws, ItemID: item, Stage: runs.StageWatch, Runner: runner})
	if err != nil {
		if errors.Is(err, runs.ErrInvalidInput) {
			_, _ = s.db.ExecContext(ctx, `UPDATE watch_periods SET skipped = ? WHERE item_id = ?`, oneLine(err.Error(), 300), item)
			s.record(ctx, audit.RecordInput{WorkspaceID: ws, EntityType: "inbox_item", EntityID: item,
				Action: "watch.skipped", Via: audit.ViaSystem, Notes: "weekly watch of " + what + ": " + err.Error()})
			return nil, err
		}
		_, _ = s.db.ExecContext(ctx, `DELETE FROM inbox_items WHERE id = ?`, item)
		return nil, err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE watch_periods SET run_id = ? WHERE item_id = ?`, run.ID, item)
	s.record(ctx, audit.RecordInput{WorkspaceID: ws, EntityType: "inbox_item", EntityID: item,
		Action: "watch.run", Via: via, Notes: "watch of " + what + " queued on " + runner + " (run " + run.ID + ")"})
	return run, nil
}

// PeriodView is what watch_record answers a period watch: the items the
// workspace closed in the period, a line of numbers each, the workspace's
// open proposals and what the weekly watches before this one said.
type PeriodView struct {
	From           time.Time      `json:"from"`
	To             time.Time      `json:"to"`
	Items          []PeriodItem   `json:"items"`
	ItemsCut       bool           `json:"items_cut,omitempty"`
	OpenProposals  []Proposal     `json:"open_proposals"`
	EarlierPeriods []EarlierWatch `json:"earlier_periods,omitempty"`
}

// PeriodItem is one closed item of a period, in numbers. Read one in full
// with watch_item_record.
type PeriodItem struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Status     string  `json:"status"`
	Template   string  `json:"template,omitempty"`
	Outcome    string  `json:"outcome,omitempty"`
	Runs       int     `json:"runs"`
	FailedRuns int     `json:"failed_runs"`
	Stops      int     `json:"stops"`
	SendBacks  int     `json:"send_backs"`
	Questions  int     `json:"questions"`
	Findings   int     `json:"findings"`
	Waived     int     `json:"waived"`
	CostUSD    float64 `json:"cost_usd"`
	// Watch: the summary of the item's newest watch, when it had one.
	Watch string `json:"watch,omitempty"`
}

func (s *Service) periodView(ctx context.Context, p *period, runID string) (*PeriodView, error) {
	v := &PeriodView{From: p.from, To: p.to, Items: []PeriodItem{}, OpenProposals: []Proposal{}}
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.id, i.title, i.status, i.template, COALESCE((SELECT o.state FROM item_outcomes o WHERE o.item_id = i.id), ''),
			(SELECT COUNT(*) FROM runs r WHERE r.item_id = i.id AND r.stage <> 'watch'),
			(SELECT COUNT(*) FROM runs r WHERE r.item_id = i.id AND r.stage <> 'watch' AND r.status = 'failed'),
			(SELECT COUNT(*) FROM audit_log a WHERE a.entity_type = 'inbox_item' AND a.entity_id = i.id AND a.action = 'inbox.retry'),
			(SELECT COUNT(*) FROM audit_log a WHERE a.entity_type = 'inbox_item' AND a.entity_id = i.id AND a.action = 'inbox.request_changes'),
			(SELECT COUNT(*) FROM questions q WHERE q.item_id = i.id),
			(SELECT COUNT(*) FROM review_findings f WHERE f.item_id = i.id AND f.source = 'run'),
			(SELECT COUNT(DISTINCT u.finding_id) FROM finding_updates u JOIN review_findings f ON f.id = u.finding_id WHERE f.item_id = i.id AND u.kind = 'waived'),
			COALESCE((SELECT SUM(r.cost_usd) FROM runs r WHERE r.item_id = i.id AND r.stage <> 'watch'), 0),
			COALESCE((SELECT r.result_summary FROM runs r WHERE r.item_id = i.id AND r.stage = 'watch' AND r.status = 'succeeded'
				ORDER BY r.created_at DESC LIMIT 1), '')
		FROM inbox_items i WHERE `+periodItems+`
		ORDER BY i.status_since_ms DESC LIMIT ?`, p.ws, p.from.UnixMilli(), p.to.UnixMilli(), maxPeriodItems+1)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var it PeriodItem
		if err := rows.Scan(&it.ID, &it.Title, &it.Status, &it.Template, &it.Outcome, &it.Runs, &it.FailedRuns, &it.Stops,
			&it.SendBacks, &it.Questions, &it.Findings, &it.Waived, &it.CostUSD, &it.Watch); err != nil {
			_ = rows.Close()
			return nil, err
		}
		v.Items = append(v.Items, it)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if len(v.Items) > maxPeriodItems {
		v.Items, v.ItemsCut = v.Items[:maxPeriodItems], true
	}
	open, err := s.proposals(ctx, `WHERE p.workspace_id = ? AND u.kind IS NULL`+notSetup, p.ws)
	if err != nil {
		return nil, err
	}
	if len(open) > maxHistoryRows {
		open = open[:maxHistoryRows]
	}
	v.OpenProposals = open
	v.EarlierPeriods, err = s.earlierWatches(ctx, `
		SELECT r.id, r.result_summary, r.created_at FROM runs r JOIN watch_periods w ON w.item_id = r.item_id
		WHERE w.workspace_id = ? AND r.stage = 'watch' AND r.status = 'succeeded' AND r.id <> ?
		ORDER BY r.created_at DESC, r.id DESC LIMIT ?`, p.ws, runID, periodPast)
	return v, err
}

// ItemRecord is the watch_item_record tool: for a period watch, one of the
// items its period covers, as watch_record answers a watch of that item.
func (s *Service) ItemRecord(ctx context.Context, itemID string) (*RecordView, error) {
	run, err := watchRun(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.periodOf(ctx, run.ItemID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("%w: watch_item_record is for a weekly watch; this watch reads its item with watch_record", ErrInvalidInput)
	}
	itemID = strings.TrimSpace(itemID)
	if !s.inPeriod(ctx, p, itemID) {
		return nil, fmt.Errorf("%w: item %s is not one of the period's items", ErrNotFound, itemID)
	}
	return s.itemRecord(ctx, itemID, "")
}
