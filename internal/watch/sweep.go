package watch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// Sweep timing: how often the server looks for items to watch, and how far
// back a closed item is still watched by itself. Items that closed before
// that (or before the setting was switched on) are watched only by hand.
const (
	sweepEvery  = time.Minute
	sweepWindow = 24 * time.Hour
)

// Start runs the sweep until ctx ends.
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
					slog.Warn("watch: sweep failed", "err", err)
				}
				if err := s.maybePeriods(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("watch: weekly watch failed", "err", err)
				}
				if err := s.maybeDigest(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("watch: digest failed", "err", err)
				}
			}
		}
	}()
}

// candidate: an item to watch by itself — at its close, or (outcome) when
// its pull request's outcome differs from the sign-off.
type candidate struct {
	item, ws string
	outcome  bool
	state    string // the outcome's state and head
	head     string
}

// Sweep queues the automatic watches: items closed (done or discarded) in
// the last day that went through the pipeline (they have runs), have no
// watch yet and were not skipped, in workspaces whose watch.mode is close.
// One watch at a time per workspace; a workspace whose watches cost the
// day's budget already skips the item, and says so once.
func (s *Service) Sweep(ctx context.Context) error {
	since := s.now().Add(-sweepWindow).UnixMilli()
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.id, i.workspace_id FROM inbox_items i
		WHERE i.kind = '' AND i.status IN ('done', 'discarded') AND i.status_since_ms >= ?
		  AND EXISTS (SELECT 1 FROM runs r WHERE r.item_id = i.id AND r.stage <> ?)
		  AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.item_id = i.id AND r.stage = ?)
		  AND NOT EXISTS (SELECT 1 FROM watch_skips k WHERE k.item_id = i.id)
		ORDER BY i.status_since_ms`, since, runs.StageWatch, runs.StageWatch)
	if err != nil {
		return err
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.item, &c.ws); err != nil {
			_ = rows.Close()
			return err
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	outs, err := s.outcomeCandidates(ctx, since)
	if err != nil {
		return err
	}
	cands = append(cands, outs...)
	busy := map[string]bool{} // a watch is queued or running, or the workspace is off
	for _, c := range cands {
		if busy[c.ws] {
			continue
		}
		set, runner, err := s.settings.Watch(ctx, c.ws)
		if err != nil {
			slog.Warn("watch: reading the workspace's settings failed", "workspace", c.ws, "err", err)
			busy[c.ws] = true
			continue
		}
		if !set.On() {
			busy[c.ws] = true
			continue
		}
		if c.outcome && !set.OnOutcome() {
			continue
		}
		active, spent, err := s.today(ctx, c.ws)
		if err != nil {
			return err
		}
		if active {
			busy[c.ws] = true // one at a time: the next sweep takes the next item
			continue
		}
		switch {
		case runner == "":
			s.skip(ctx, c, "no runner for the watch: set watch.runner or a review runner")
			continue
		case spent >= set.Budget():
			s.skip(ctx, c, fmt.Sprintf("the day's budget for watches ($%.2f) is spent ($%.2f)", set.Budget(), spent))
			continue
		}
		run, err := s.runs.Queue(ctx, runs.QueueInput{WorkspaceID: c.ws, ItemID: c.item, Stage: runs.StageWatch, Runner: runner})
		if err != nil {
			// A refusal is the item's for good; anything else (the database
			// busy) is tried again by the next sweep.
			if errors.Is(err, runs.ErrInvalidInput) {
				s.skip(ctx, c, "the watch could not be queued: "+err.Error())
			} else {
				slog.Warn("watch: queueing failed", "item", c.item, "err", err)
			}
			busy[c.ws] = true
			continue
		}
		if c.outcome {
			s.handledOutcome(ctx, c, run.ID, "")
		}
		busy[c.ws] = true
	}
	return nil
}

// outcomeCandidates: done items whose outcome, recorded since since,
// differs from the sign-off — closed without merging, still open at the
// end of the window, or merged at another commit than the signed-off head
// — and that state and head was not handled yet. An item a watch is still
// reading waits for it.
func (s *Service) outcomeCandidates(ctx context.Context, since int64) ([]candidate, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.id, i.workspace_id, o.state, o.head_sha FROM item_outcomes o
		JOIN inbox_items i ON i.id = o.item_id
		WHERE i.status = 'done' AND o.reported_ms >= ?
		  AND (o.state IN ('closed', 'open') OR (o.state = 'merged' AND o.head_sha <> '' AND o.head_sha <> COALESCE((
		       SELECT r.head_sha FROM runs r WHERE r.item_id = i.id AND r.stage IN ('implement', 'branch_review')
		         AND r.status = 'succeeded' AND r.head_sha <> '' ORDER BY r.created_at DESC, r.id DESC LIMIT 1), '')))
		  AND NOT EXISTS (SELECT 1 FROM watch_outcomes h WHERE h.item_id = i.id AND h.state = o.state AND h.head_sha = o.head_sha)
		  AND NOT EXISTS (SELECT 1 FROM runs w WHERE w.item_id = i.id AND w.stage = ? AND w.status IN ('queued', 'claimed', 'running', 'paused'))
		ORDER BY o.reported_ms`, since, runs.StageWatch)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []candidate
	for rows.Next() {
		c := candidate{outcome: true}
		if err := rows.Scan(&c.item, &c.ws, &c.state, &c.head); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// handledOutcome records that an outcome was watched (run) or skipped
// (reason), so it is not taken again.
func (s *Service) handledOutcome(ctx context.Context, c candidate, runID, skipped string) {
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO watch_outcomes (item_id, state, head_sha, run_id, skipped, created_ms) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (item_id) DO UPDATE SET state = excluded.state, head_sha = excluded.head_sha,
			run_id = excluded.run_id, skipped = excluded.skipped, created_ms = excluded.created_ms`,
		c.item, c.state, c.head, runID, skipped, s.now().UnixMilli()); err != nil {
		slog.Warn("watch: recording a handled outcome failed", "item", c.item, "err", err)
	}
}

// today reports whether a watch or distil of the workspace is in flight,
// and what they cost since the start of the day (UTC): the two share one
// budget and run one at a time (internal/prefs reads it the same way).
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

// skip records why an item's automatic watch did not run, once, with an
// audit entry.
func (s *Service) skip(ctx context.Context, c candidate, reason string) {
	if c.outcome {
		s.handledOutcome(ctx, c, "", reason)
		s.record(ctx, audit.RecordInput{WorkspaceID: c.ws, EntityType: "inbox_item", EntityID: c.item,
			Action: "watch.skipped", Via: audit.ViaSystem, Notes: "outcome " + c.state + ": " + reason})
		return
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO watch_skips (item_id, reason, created_ms) VALUES (?, ?, ?) ON CONFLICT (item_id) DO NOTHING`,
		c.item, reason, s.now().UnixMilli())
	if err != nil {
		slog.Warn("watch: recording a skip failed", "item", c.item, "err", err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	s.record(ctx, audit.RecordInput{WorkspaceID: c.ws, EntityType: "inbox_item", EntityID: c.item,
		Action: "watch.skipped", Via: audit.ViaSystem, Notes: reason})
}
