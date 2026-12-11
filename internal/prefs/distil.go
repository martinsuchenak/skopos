package prefs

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
	"github.com/martinsuchenak/skopos/internal/captures"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// The weekly distil: Mondays from distilHour UTC (after the weekly watch,
// before the digest), per person and workspace with at least minCaptures
// captures since their last distil there, reading at most distilReach back.
const (
	distilHour   = 7
	minCaptures  = 5
	distilReach  = 30 * 24 * time.Hour
	distilEvery  = 6 * 24 * time.Hour
	sweepEvery   = time.Minute
	maxCaptures  = 300
	maxDecisions = 200
	promptCut    = 4 << 10
	contextCut   = 1 << 10
)

// decisionActions are the gate decisions a distil reads: what a person
// said to agents' work.
var decisionActions = []string{"inbox.approve", "inbox.request_changes", "inbox.retry", "inbox.finding_waive",
	"inbox.reject", "inbox.mark_done", "inbox.answer", "inbox.second_opinion", "inbox.findings_send_back"}

// owner is root's person (server.owner, captures.RootPerson when unset):
// decisions made with the root key are theirs.
func (s *Service) SetOwner(owner string) { s.owner = strings.TrimSpace(owner) }

func (s *Service) rootPerson() string {
	if s.owner != "" {
		return s.owner
	}
	return captures.RootPerson
}

// Start runs the weekly distil sweep until ctx ends.
func (s *Service) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(sweepEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("prefs: distil sweep failed", "err", err)
				}
			}
		}
	}()
}

// distil is a distil_runs row.
type distil struct {
	item, ws, person string
	from, to         time.Time
}

func (s *Service) distilOf(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, itemID string) (*distil, error) {
	var d distil
	var from, to int64
	err := q.QueryRowContext(ctx, `SELECT item_id, workspace_id, person, from_ms, to_ms FROM distil_runs WHERE item_id = ?`, itemID).
		Scan(&d.item, &d.ws, &d.person, &from, &to)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: no distil for item %s", ErrNotFound, itemID)
	}
	if err != nil {
		return nil, err
	}
	d.from, d.to = time.UnixMilli(from).UTC(), time.UnixMilli(to).UTC()
	return &d, nil
}

// holdingStatuses are the run statuses of a distil that holds its captures:
// in flight or succeeded. Only failed and cancelled ones give them back.
const holdingStatuses = `('queued', 'claimed', 'running', 'paused', 'interrupted', 'succeeded')`

// since is where a person's next distil in a workspace starts: their last
// one's end, at most distilReach back.
func (s *Service) since(ctx context.Context, ws, person string) (time.Time, error) {
	var last sql.NullInt64
	// A distil that failed or was cancelled leaves its captures for the
	// next; one that succeeded or is still in flight holds them.
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(d.to_ms) FROM distil_runs d JOIN runs r ON r.id = d.run_id
		WHERE d.workspace_id = ? AND d.person = ? AND r.status IN `+holdingStatuses, ws, person).Scan(&last); err != nil {
		return time.Time{}, err
	}
	reach := s.now().Add(-distilReach)
	if last.Valid && time.UnixMilli(last.Int64).After(reach) {
		return time.UnixMilli(last.Int64).UTC(), nil
	}
	return reach.UTC(), nil
}

// Sweep queues the weekly distils that are due.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.now().UTC()
	if now.Weekday() != time.Monday || now.Hour() < distilHour {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.workspace_id, c.person, COUNT(*) FROM captures c
		WHERE c.workspace_id <> '' AND c.captured_ms >= ?
		  AND EXISTS (SELECT 1 FROM distil_weekly o WHERE o.workspace_id = c.workspace_id AND o.person = c.person)
		  AND c.captured_ms >= COALESCE((SELECT MAX(d.to_ms) FROM distil_runs d JOIN runs r ON r.id = d.run_id
		      WHERE d.workspace_id = c.workspace_id AND d.person = c.person AND r.status IN `+holdingStatuses+`), 0)
		  AND NOT EXISTS (SELECT 1 FROM distil_runs d WHERE d.workspace_id = c.workspace_id AND d.person = c.person AND d.created_ms > ?)
		GROUP BY c.workspace_id, c.person HAVING COUNT(*) >= ? ORDER BY 1, 2`,
		now.Add(-distilReach).UnixMilli(), now.Add(-distilEvery).UnixMilli(), minCaptures)
	if err != nil {
		return err
	}
	type pair struct{ ws, person string }
	var due []pair
	for rows.Next() {
		var p pair
		var n int
		if err := rows.Scan(&p.ws, &p.person, &n); err != nil {
			_ = rows.Close()
			return err
		}
		due = append(due, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	busy := map[string]bool{}
	for _, p := range due {
		if busy[p.ws] {
			continue
		}
		set, runner, err := s.settings.Watch(ctx, p.ws)
		if err != nil || !set.OnDistil() || runner == "" {
			busy[p.ws] = true
			continue
		}
		active, spent, err := s.today(ctx, p.ws)
		if err != nil {
			return err
		}
		if active || spent >= set.Budget() {
			busy[p.ws] = true
			continue
		}
		from, err := s.since(ctx, p.ws, p.person)
		if err != nil {
			return err
		}
		if _, err := s.startDistil(ctx, p.ws, p.person, from, now.Truncate(time.Minute), runner, audit.ViaSystem); err != nil && !errors.Is(err, ErrConflict) {
			slog.Warn("prefs: starting a distil failed", "workspace", p.ws, "person", p.person, "err", err)
		}
		busy[p.ws] = true
	}
	return nil
}

// today: a watch or distil of the workspace in flight, and what they cost
// today (UTC) — the watcher's budget, shared.
func (s *Service) today(ctx context.Context, ws string) (bool, float64, error) {
	now := s.now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var active int
	var spent sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(status IN ('queued', 'claimed', 'running', 'paused')), 0),
			SUM(CASE WHEN created_at >= ? THEN cost_usd END)
		FROM runs WHERE workspace_id = ? AND stage IN (?, ?)`, dbtime.Format(day), ws, runs.StageWatch, runs.StageDistil).Scan(&active, &spent)
	return active > 0, spent.Float64, err
}

// Weekly reports whether the caller asked for the weekly distil of their
// captures in ws.
func (s *Service) Weekly(ctx context.Context, ws string) (bool, error) {
	person, err := s.ownPerson(ctx, ws)
	if err != nil {
		return false, err
	}
	var n int
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM distil_weekly WHERE workspace_id = ? AND person = ?`, ws, person).Scan(&n)
	return n > 0, err
}

// SetWeekly switches the weekly distil of the caller's own captures in ws
// on or off: a person's captures are distilled only when they asked.
func (s *Service) SetWeekly(ctx context.Context, ws string, on bool, via string) error {
	person, err := s.ownPerson(ctx, ws)
	if err != nil {
		return err
	}
	var res sql.Result
	if on {
		res, err = s.db.ExecContext(ctx, `INSERT INTO distil_weekly (workspace_id, person, created_ms) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			ws, person, s.now().UnixMilli())
	} else {
		res, err = s.db.ExecContext(ctx, `DELETE FROM distil_weekly WHERE workspace_id = ? AND person = ?`, ws, person)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		action := "preference.weekly_off"
		if on {
			action = "preference.weekly_on"
		}
		s.record(ctx, audit.RecordInput{WorkspaceID: ws, EntityType: "workspace", EntityID: ws, Action: action, Via: via,
			Notes: "weekly distil of " + person + "'s captures"})
	}
	return nil
}

// ownPerson is the caller's person, for a workspace in its scope.
func (s *Service) ownPerson(ctx context.Context, ws string) (string, error) {
	p := auth.PrincipalFromContext(ctx)
	if err := notAgent(p); err != nil {
		return "", err
	}
	person, err := captures.PersonOf(p)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(ws) == "" {
		return "", fmt.Errorf("%w: workspace_id is required", ErrInvalidInput)
	}
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return "", err
	}
	return person, nil
}

// RunDistil distils the caller's own captures in a workspace now, from
// their last distil there (at most 30 days back). The mode and the day's
// budget do not apply.
// One distil of a person's captures in a workspace runs at a time.
func (s *Service) RunDistil(ctx context.Context, ws, via string) (*runs.Run, error) {
	p := auth.PrincipalFromContext(ctx)
	if err := notAgent(p); err != nil {
		return nil, err
	}
	person, err := captures.PersonOf(p)
	if err != nil {
		return nil, err
	}
	ws = strings.TrimSpace(ws)
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	_, runner, err := s.settings.Watch(ctx, ws)
	if err != nil {
		return nil, err
	}
	if runner == "" {
		return nil, fmt.Errorf("%w: no runner for the distil: set watch.runner or a review runner", ErrInvalidInput)
	}
	var active int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM distil_runs d JOIN runs r ON r.id = d.run_id
		WHERE d.workspace_id = ? AND d.person = ? AND r.status IN ('queued', 'claimed', 'running', 'paused', 'interrupted')`, ws, person).Scan(&active); err != nil {
		return nil, err
	}
	if active > 0 {
		return nil, fmt.Errorf("%w: a distil of your captures in this workspace is still running", ErrConflict)
	}
	from, err := s.since(ctx, ws, person)
	if err != nil {
		return nil, err
	}
	// Up to now: a person who presses it right after a session wants
	// that session's prompts in.
	to := s.now().UTC()
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM captures WHERE person = ? AND workspace_id = ? AND captured_ms >= ? AND captured_ms < ?`,
		person, ws, from.UnixMilli(), to.UnixMilli()).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("%w: no captured prompts of yours in this workspace since %s", ErrInvalidInput, from.Format("2006-01-02 15:04"))
	}
	return s.startDistil(ctx, ws, person, from, to, runner, via)
}

// startDistil creates the hidden item and its row in one transaction, then
// queues the run; a failed queue removes both.
func (s *Service) startDistil(ctx context.Context, ws, person string, from, to time.Time, runner, via string) (*runs.Run, error) {
	now := s.now()
	item := ids.New()
	title := "Distil: " + person
	content := fmt.Sprintf("A distil of %s's captured prompts and decisions in this workspace from %s to %s (UTC) into candidate preferences.",
		person, from.Format("2006-01-02 15:04"), to.Format("2006-01-02 15:04"))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// The item's person is the distil's: only they (and root) read it, its
	// run or the run's log.
	if _, err := tx.ExecContext(ctx, `INSERT INTO inbox_items (id, workspace_id, title, content, status, author_agent_id, kind, person, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'done', 'distil', ?, ?, ?, ?)`, item, ws, title, content, inbox.KindDistil, person, dbtime.Format(now), dbtime.Format(now)); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	// A distil from the same point that failed gives its place up: its
	// captures were never settled (since). Its item and run stay.
	if _, err := tx.ExecContext(ctx, `DELETE FROM distil_runs WHERE workspace_id = ? AND person = ? AND from_ms = ? AND run_id <> ''
		AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.id = distil_runs.run_id AND r.status IN `+holdingStatuses+`)`,
		ws, person, from.UnixMilli()); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO distil_runs (item_id, workspace_id, person, from_ms, to_ms, created_ms) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id, person, from_ms) DO NOTHING`, item, ws, person, from.UnixMilli(), to.UnixMilli(), now.UnixMilli())
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if k, _ := res.RowsAffected(); k == 0 {
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: a distil from this point is running or ran", ErrConflict)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	run, err := s.runs.Queue(ctx, runs.QueueInput{WorkspaceID: ws, ItemID: item, Stage: runs.StageDistil, Runner: runner})
	if err != nil {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM inbox_items WHERE id = ?`, item)
		return nil, err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE distil_runs SET run_id = ? WHERE item_id = ?`, run.ID, item)
	s.record(ctx, audit.RecordInput{WorkspaceID: ws, EntityType: "inbox_item", EntityID: item,
		Action: "preference.distil", Via: via, Notes: "distil of " + person + " queued on " + runner + " (run " + run.ID + ")"})
	return run, nil
}
