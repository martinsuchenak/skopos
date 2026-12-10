package cleanup

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/martinsuchenak/skopos/internal/dbtime"
)

func addItem(t *testing.T, db *sql.DB, id, status, planID string, closed time.Time) {
	t.Helper()
	ts := dbtime.Format(closed)
	var plan any
	if planID != "" {
		plan = planID
		if _, err := db.Exec(`INSERT INTO plans (id, name, author_agent_id, status, created_at, updated_at) VALUES (?, 'p', 'a', 'completed', ?, ?)`, planID, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO inbox_items (id, workspace_id, title, author_agent_id, status, plan_id, created_at, updated_at) VALUES (?, 'ws', ?, 'a', ?, ?, ?, ?)`,
		id, id, status, plan, ts, ts); err != nil {
		t.Fatal(err)
	}
	// Recent updated_at: only the close time may decide.
	if _, err := db.Exec(`UPDATE inbox_items SET status_since_ms = ?, updated_at = ? WHERE id = ?`, closed.UnixMilli(), dbtime.Format(time.Now()), id); err != nil {
		t.Fatal(err)
	}
}

func addRun(t *testing.T, db *sql.DB, id, item, prURL string) {
	t.Helper()
	ts := dbtime.Format(time.Now().Add(-500 * 24 * time.Hour))
	if _, err := db.Exec(`INSERT INTO runs (id, workspace_id, item_id, stage, status, pr_url, created_at, updated_at) VALUES (?, 'ws', ?, 'implement', 'succeeded', ?, ?, ?)`,
		id, item, prURL, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO run_logs (run_id, workspace_id, created_ms, lines, bytes, body) VALUES (?, 'ws', ?, 1, 1, x'00')`,
		id, time.Now().Add(-500*24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
}

func exists(t *testing.T, db *sql.DB, query, id string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(query, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// Items and run logs are kept by their own ages, counted from when the
// item closed: a plan goes with its item, an item waiting for its
// branch's outcome is held, and an open item keeps its run logs.
func TestRecordAges(t *testing.T) {
	db := testDB(t)
	now := time.Now().UTC()
	day := 24 * time.Hour
	addItem(t, db, "old-done", "done", "plan-old", now.Add(-50*day))
	addItem(t, db, "recent-done", "done", "plan-recent", now.Add(-5*day))
	addItem(t, db, "old-discarded", "discarded", "", now.Add(-50*day))
	addItem(t, db, "open", "planning", "", now.Add(-300*day))
	// Signed off 20 days ago, a pull request, no outcome yet: held.
	addItem(t, db, "waiting-outcome", "done", "", now.Add(-20*day))
	addRun(t, db, "r-waiting", "waiting-outcome", "https://forge/o/r/pull/1")
	addRun(t, db, "r-old", "old-done", "")
	addRun(t, db, "r-recent", "recent-done", "")
	addRun(t, db, "r-open", "open", "")
	addRun(t, db, "r-gone", "deleted-before", "")

	c := NewCleaner(db, 24*time.Hour, nil, nil).SetRecordAges(10*day, 10*day)
	if err := c.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	item := `SELECT COUNT(*) FROM inbox_items WHERE id = ?`
	plan := `SELECT COUNT(*) FROM plans WHERE id = ?`
	logs := `SELECT COUNT(*) FROM run_logs WHERE run_id = ?`
	for id, want := range map[string]bool{"old-done": false, "old-discarded": false, "recent-done": true, "open": true, "waiting-outcome": true} {
		if got := exists(t, db, item, id); got != want {
			t.Errorf("item %s kept = %v, want %v", id, got, want)
		}
	}
	if exists(t, db, plan, "plan-old") || !exists(t, db, plan, "plan-recent") {
		t.Error("a plan goes with its item, and only then (not as an old completed plan)")
	}
	for id, want := range map[string]bool{"r-old": false, "r-gone": false, "r-recent": true, "r-open": true} {
		if got := exists(t, db, logs, id); got != want {
			t.Errorf("run log %s kept = %v, want %v", id, got, want)
		}
	}
	if exists(t, db, `SELECT COUNT(*) FROM runs WHERE id = ?`, "r-old") == false {
		t.Error("runs stay")
	}

	// Past the hold, the item waiting for its outcome goes too.
	if _, err := db.Exec(`UPDATE inbox_items SET status_since_ms = ? WHERE id = 'waiting-outcome'`, now.Add(-outcomeHold-day).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := c.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(t, db, item, "waiting-outcome") {
		t.Error("the outcome hold ends")
	}

	// 0 keeps them.
	addItem(t, db, "kept", "done", "", now.Add(-1000*day))
	if err := NewCleaner(db, 24*time.Hour, nil, nil).SetRecordAges(0, 0).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !exists(t, db, item, "kept") || !exists(t, db, logs, "r-recent") {
		t.Error("an age of 0 keeps items and run logs")
	}
}
