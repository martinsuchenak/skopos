package cleanup

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/paularlott/logger"

	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/inbox"
)

// The item's record (the item, its plan, its runs' logs) is kept by its own
// ages, counted from when the item closed (done or discarded), not by the
// general retention: an analysis after the job, or the branch's outcome
// 30 days on, needs the record well after the item stopped changing.

// The defaults of cleanup.items_days and cleanup.run_logs_days.
const (
	DefaultItemsDays   = 400
	DefaultRunLogsDays = 120
)

// itemBatch bounds one delete of items or run logs (the write lock is
// released between batches).
const itemBatch = 500

// outcomeHold: a done item with a pull request and no outcome yet is kept
// this long after its sign-off, so its outcome check can still be made
// (the window, and a week for workers that were away).
const outcomeHold = inbox.OutcomeWindow + 7*24*time.Hour

// closedBefore is the SQL condition "item i closed before ?ms" (an item
// from before status_since_ms falls back to updated_at, the second ?).
const closedBefore = `(CASE WHEN i.status_since_ms IS NOT NULL THEN i.status_since_ms < ? ELSE i.updated_at < ? END)`

// deleteClosedItems deletes done and discarded items that closed before
// cutoff, with the plans only they link to, in batches. An item still
// waiting for its branch's outcome is held (outcomeHold), and so is one a
// watch is reading.
func (c *Cleaner) deleteClosedItems(ctx context.Context, cutoff, now time.Time) (items, plans int64, err error) {
	for {
		n, p, err := c.deleteItemBatch(ctx, cutoff, now)
		items += n
		plans += p
		if err != nil || n < itemBatch || ctx.Err() != nil {
			if err == nil {
				err = ctx.Err()
			}
			return items, plans, err
		}
	}
}

func (c *Cleaner) deleteItemBatch(ctx context.Context, cutoff, now time.Time) (int64, int64, error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `
		SELECT i.id, COALESCE(i.plan_id, '') FROM inbox_items i
		WHERE i.status IN ('done', 'discarded') AND `+closedBefore+`
		  AND NOT (i.status = 'done' AND COALESCE(i.status_since_ms, 0) > ?
		       AND NOT EXISTS (SELECT 1 FROM item_outcomes o WHERE o.item_id = i.id)
		       AND EXISTS (SELECT 1 FROM runs r WHERE r.item_id = i.id AND r.stage = 'implement' AND r.status = 'succeeded' AND r.pr_url != ''))
		  AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.item_id = i.id AND r.stage IN ('watch', 'distil')
		       AND r.status IN ('queued', 'claimed', 'running', 'paused'))
		LIMIT ?`,
		cutoff.UnixMilli(), dbtime.Format(cutoff), now.Add(-outcomeHold).UnixMilli(), itemBatch)
	if err != nil {
		return 0, 0, fmt.Errorf("reading closed items: %w", err)
	}
	var ids, planIDs []any
	for rows.Next() {
		var id, plan string
		if err := rows.Scan(&id, &plan); err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		ids = append(ids, id)
		if plan != "" {
			planIDs = append(planIDs, plan)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(ids) == 0 {
		return 0, 0, nil
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM inbox_items WHERE id IN (`+marks(len(ids))+`)`, ids...)
	if err != nil {
		return 0, 0, fmt.Errorf("deleting closed items: %w", err)
	}
	items, _ := res.RowsAffected()
	var plans int64
	if len(planIDs) > 0 {
		// Plan items and revisions go through ON DELETE CASCADE.
		res, err := tx.ExecContext(ctx, `DELETE FROM plans WHERE id IN (`+marks(len(planIDs))+`)
			AND NOT EXISTS (SELECT 1 FROM inbox_items WHERE inbox_items.plan_id = plans.id)`, planIDs...)
		if err != nil {
			return 0, 0, fmt.Errorf("deleting closed items' plans: %w", err)
		}
		plans, _ = res.RowsAffected()
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return items, plans, nil
}

// deleteRunLogs deletes the logs of runs whose item closed before cutoff,
// or no longer exists, in batches. A run of an item still open keeps its
// log however old it is.
func (c *Cleaner) deleteRunLogs(ctx context.Context, cutoff time.Time) (int64, error) {
	var total int64
	for {
		res, err := c.db.ExecContext(ctx, `
			DELETE FROM run_logs WHERE seq IN (
				SELECT l.seq FROM run_logs l WHERE l.run_id IN (
					SELECT r.id FROM runs r LEFT JOIN inbox_items i ON i.id = r.item_id
					WHERE i.id IS NULL OR (i.status IN ('done', 'discarded') AND `+closedBefore+`))
				LIMIT ?)`,
			cutoff.UnixMilli(), dbtime.Format(cutoff), itemBatch)
		if err != nil {
			return total, fmt.Errorf("deleting old run logs: %w", err)
		}
		n, _ := res.RowsAffected()
		total += n
		if n < itemBatch || ctx.Err() != nil {
			return total, ctx.Err()
		}
	}
}

func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// LogSizes logs how much each kind of record holds: what the retention
// settings weigh (serve calls it once at start).
func LogSizes(ctx context.Context, db *sql.DB, log logger.Logger) {
	if log == nil {
		return
	}
	var logRows, logGz, logRaw, items, itemBytes, closed, runs, events int64
	q := func(dst []any, query string) {
		if err := db.QueryRowContext(ctx, query).Scan(dst...); err != nil {
			log.Warn("reading the record's size", "error", err)
		}
	}
	q([]any{&logRows, &logGz, &logRaw}, `SELECT COUNT(*), COALESCE(SUM(length(body)), 0), COALESCE(SUM(bytes), 0) FROM run_logs`)
	q([]any{&items, &itemBytes, &closed}, `SELECT COUNT(*), COALESCE(SUM(length(content)), 0), COALESCE(SUM(status IN ('done', 'discarded')), 0) FROM inbox_items`)
	q([]any{&runs}, `SELECT COUNT(*) FROM runs`)
	q([]any{&events}, `SELECT COUNT(*) FROM integration_events`)
	log.Info("stored record",
		"run_log_batches", logRows, "run_log_bytes_gzipped", logGz, "run_log_bytes", logRaw,
		"items", items, "items_closed", closed, "item_content_bytes", itemBytes,
		"runs", runs, "integration_events", events)
}
