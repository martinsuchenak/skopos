package inbox

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/db"
	"github.com/martinsuchenak/skopos/internal/dbtime"
)

func outcomeStack(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "test.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(on)&_txlock=immediate"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.RunMigrations(sqlDB); err != nil {
		t.Fatal(err)
	}
	svc := NewService(NewStorage(sqlDB))
	svc.SetAuditRecorder(audit.NewService(audit.NewStorage(sqlDB)))
	return svc, sqlDB
}

// signedOff makes an item done since `since`, with an implementation that
// opened prURL (none when ""), at head.
func signedOff(t *testing.T, svc *Service, sqlDB *sql.DB, title, prURL, head string, since time.Time) *Item {
	t.Helper()
	item := mustCreate(t, svc, context.Background(), title)
	if _, err := sqlDB.Exec(`UPDATE inbox_items SET status = 'done' WHERE id = ?`, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`UPDATE inbox_items SET status_since_ms = ? WHERE id = ?`, since.UnixMilli(), item.ID); err != nil {
		t.Fatal(err)
	}
	now := dbtime.Format(since.Add(-time.Hour))
	if _, err := sqlDB.Exec(`INSERT INTO runs (id, workspace_id, item_id, stage, status, pr_url, head_sha, created_at, updated_at) VALUES (?, 'ws-a', ?, 'implement', 'succeeded', ?, ?, ?, ?)`,
		"run-"+item.ID, item.ID, prURL, head, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO approvals (id, workspace_id, item_id, gate, subject, decision, actor, created_at) VALUES (?, 'ws-a', ?, 'review', ?, 'approved', 'root', ?)`,
		"ap-"+item.ID, item.ID, head, now); err != nil {
		t.Fatal(err)
	}
	return item
}

func workerCtx(keyID string, workspaces ...string) context.Context {
	ws := map[string]struct{}{}
	for _, w := range workspaces {
		ws[w] = struct{}{}
	}
	return auth.WithPrincipal(context.Background(), &auth.Principal{KeyID: keyID, Workspaces: ws, Worker: true})
}

// The server hands out the look-ups of signed-off items' pull requests:
// only items with a pull request and no outcome, only to worker keys and
// only in their scope, one worker at a time; an open pull request comes
// back later, a merged one is recorded with its head, failures are counted
// and parked, and the window's end records an open one.
func TestOutcomeChecks(t *testing.T) {
	svc, sqlDB := outcomeStack(t)
	now := time.Now().UTC()
	fresh := signedOff(t, svc, sqlDB, "fresh", "https://forge/o/r/pull/1", "aaa111", now.Add(-time.Hour))
	old := signedOff(t, svc, sqlDB, "past the window", "https://forge/o/r/pull/2", "bbb222", now.Add(-OutcomeWindow-time.Hour))
	signedOff(t, svc, sqlDB, "no pull request", "", "ccc333", now.Add(-time.Hour))
	reported := signedOff(t, svc, sqlDB, "already reported", "https://forge/o/r/pull/3", "ddd444", now.Add(-time.Hour))
	if _, err := svc.RecordOutcome(context.Background(), reported.ID, OutcomeInput{State: OutcomeMerged}); err != nil {
		t.Fatal(err)
	}
	mustCreate(t, svc, context.Background(), "still open item")

	// Who may ask.
	person := auth.WithPrincipal(context.Background(), &auth.Principal{KeyID: "k-person", Workspaces: map[string]struct{}{"ws-a": {}}, Approver: true})
	if _, err := svc.ClaimOutcomeChecks(person, "worker-1", []string{"ws-a"}); !errors.Is(err, auth.ErrOutOfScope) {
		t.Fatalf("a person's key gets no look-ups: %v", err)
	}
	run := auth.WithPrincipal(context.Background(), &auth.Principal{KeyID: "run:r1", Workspaces: map[string]struct{}{"ws-a": {}}, Worker: true, Run: &auth.RunIdentity{ID: "r1", WorkspaceID: "ws-a"}})
	if _, err := svc.ClaimOutcomeChecks(run, "worker-1", []string{"ws-a"}); !errors.Is(err, auth.ErrOutOfScope) {
		t.Fatalf("a run's token gets no look-ups: %v", err)
	}
	if got, err := svc.ClaimOutcomeChecks(workerCtx("k-b", "ws-b"), "worker-b", []string{"ws-a"}); err != nil || len(got) != 0 {
		t.Fatalf("a workspace outside the key's scope: %+v, %v", got, err)
	}

	w1 := workerCtx("k-1", "ws-a")
	got, err := svc.ClaimOutcomeChecks(w1, "worker-1", []string{"ws-a"})
	if err != nil {
		t.Fatal(err)
	}
	byItem := map[string]OutcomeCheck{}
	for _, c := range got {
		byItem[c.ItemID] = c
	}
	if len(got) != 2 || byItem[fresh.ID].PRURL != "https://forge/o/r/pull/1" || byItem[fresh.ID].SignedHead != "aaa111" || byItem[fresh.ID].Final ||
		!byItem[old.ID].Final {
		t.Fatalf("the two items with a pull request and no outcome, the old one final: %+v", got)
	}
	// Leased: another worker gets nothing, and may not answer for them.
	w2 := workerCtx("k-2", "ws-a")
	if again, _ := svc.ClaimOutcomeChecks(w2, "worker-2", []string{"ws-a"}); len(again) != 0 {
		t.Fatalf("leased checks are not handed out twice: %+v", again)
	}
	if err := svc.ReportOutcomeCheck(w2, "worker-2", fresh.ID, OutcomeCheckResult{State: OutcomeMerged}); !errors.Is(err, ErrCheckNotHeld) {
		t.Fatalf("a worker that does not hold the check: %v", err)
	}
	// The same id under another key does not hold it either.
	if err := svc.ReportOutcomeCheck(w2, "worker-1", fresh.ID, OutcomeCheckResult{State: OutcomeMerged}); !errors.Is(err, ErrCheckNotHeld) {
		t.Fatalf("the worker id is not enough: %v", err)
	}

	// Still open: looked up again in an hour, nothing recorded.
	if err := svc.ReportOutcomeCheck(w1, "worker-1", fresh.ID, OutcomeCheckResult{State: OutcomeOpen}); err != nil {
		t.Fatal(err)
	}
	it, _ := svc.GetItem(context.Background(), fresh.ID)
	if it.Outcome != nil || it.OutcomeCheck == nil || it.OutcomeCheck.LastChecked == nil || it.OutcomeCheck.LastError != "" {
		t.Fatalf("open, looked up: %+v %+v", it.Outcome, it.OutcomeCheck)
	}
	var next int64
	_ = sqlDB.QueryRow(`SELECT next_ms FROM outcome_checks WHERE item_id = ?`, fresh.ID).Scan(&next)
	if d := time.UnixMilli(next).Sub(now); d < 50*time.Minute || d > 70*time.Minute {
		t.Fatalf("hourly in the first week: next in %v", d)
	}

	// Past the window, open is final.
	if err := svc.ReportOutcomeCheck(w1, "worker-1", old.ID, OutcomeCheckResult{State: OutcomeOpen}); err != nil {
		t.Fatal(err)
	}
	if o, _ := svc.GetOutcome(context.Background(), old.ID); o == nil || o.State != OutcomeOpen || o.PRURL != "https://forge/o/r/pull/2" || o.ReportedBy != "worker-1" {
		t.Fatalf("open recorded at the window's end: %+v", o)
	}

	// Due again: a merge is recorded with the head, and the check goes.
	if _, err := sqlDB.Exec(`UPDATE outcome_checks SET next_ms = 0`); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.ClaimOutcomeChecks(w2, "worker-2", []string{"ws-a"}); len(got) != 1 || got[0].ItemID != fresh.ID {
		t.Fatalf("due again, to any worker: %+v", got)
	}
	merged := now.Add(-time.Minute).Truncate(time.Second)
	if err := svc.ReportOutcomeCheck(w2, "worker-2", fresh.ID, OutcomeCheckResult{State: OutcomeMerged, MergeSHA: "m1", HeadSHA: "eee555", MergedAt: &merged}); err != nil {
		t.Fatal(err)
	}
	it, _ = svc.GetItem(context.Background(), fresh.ID)
	if it.Outcome == nil || it.Outcome.State != OutcomeMerged || it.Outcome.HeadSHA != "eee555" || it.Outcome.MergeSHA != "m1" || it.OutcomeCheck != nil {
		t.Fatalf("merged, with the head at merge: %+v %+v", it.Outcome, it.OutcomeCheck)
	}
	var rows int
	_ = sqlDB.QueryRow(`SELECT COUNT(*) FROM outcome_checks`).Scan(&rows)
	if rows != 0 {
		t.Fatalf("recorded outcomes leave no checks: %d", rows)
	}

	// Failures are counted and parked after outcomeParkAfter in a row.
	failing := signedOff(t, svc, sqlDB, "failing", "https://forge/o/r/pull/9", "fff666", now.Add(-time.Hour))
	for i := 0; i < outcomeParkAfter; i++ {
		if _, err := sqlDB.Exec(`UPDATE outcome_checks SET next_ms = 0`); err != nil {
			t.Fatal(err)
		}
		if got, _ := svc.ClaimOutcomeChecks(w1, "worker-1", []string{"ws-a"}); len(got) != 1 {
			t.Fatalf("try %d: %+v", i, got)
		}
		if err := svc.ReportOutcomeCheck(w1, "worker-1", failing.ID, OutcomeCheckResult{Error: "the forge answered 403"}); err != nil {
			t.Fatal(err)
		}
	}
	it, _ = svc.GetItem(context.Background(), failing.ID)
	if it.OutcomeCheck == nil || it.OutcomeCheck.LastError != "the forge answered 403" || !it.OutcomeCheck.Parked {
		t.Fatalf("parked with its reason: %+v", it.OutcomeCheck)
	}
	_ = sqlDB.QueryRow(`SELECT next_ms FROM outcome_checks WHERE item_id = ?`, failing.ID).Scan(&next)
	if d := time.Until(time.UnixMilli(next)); d < 23*time.Hour {
		t.Fatalf("a parked check is tried daily: next in %v", d)
	}
}

// Past the window, a look-up that keeps failing is given up; the item
// keeps the reason, and a deleted item takes its check with it.
func TestOutcomeCheckGivesUp(t *testing.T) {
	svc, sqlDB := outcomeStack(t)
	old := signedOff(t, svc, sqlDB, "gone PR", "https://forge/o/r/pull/5", "aaa", time.Now().Add(-OutcomeWindow-time.Hour))
	w := workerCtx("k-1", "ws-a")
	for i := 0; i < outcomeParkAfter; i++ {
		if _, err := sqlDB.Exec(`UPDATE outcome_checks SET next_ms = 0`); err != nil {
			t.Fatal(err)
		}
		if got, _ := svc.ClaimOutcomeChecks(w, "worker-1", []string{"ws-a"}); len(got) != 1 {
			t.Fatalf("try %d: %+v", i, got)
		}
		if err := svc.ReportOutcomeCheck(w, "worker-1", old.ID, OutcomeCheckResult{Error: "the forge answered 404"}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := svc.ClaimOutcomeChecks(w, "worker-1", []string{"ws-a"}); len(got) != 0 {
		t.Fatalf("given up: %+v", got)
	}
	it, _ := svc.GetItem(context.Background(), old.ID)
	if it.OutcomeCheck == nil || !it.OutcomeCheck.GaveUp || it.OutcomeCheck.LastError != "the forge answered 404" {
		t.Fatalf("the item says it was given up: %+v", it.OutcomeCheck)
	}
	if err := svc.store.DeleteItem(context.Background(), old.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = sqlDB.QueryRow(`SELECT COUNT(*) FROM outcome_checks`).Scan(&n)
	if n != 0 {
		t.Fatalf("the check goes with its item: %d left", n)
	}
}

func TestNextOutcomeCheck(t *testing.T) {
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		age, want time.Duration
	}{
		{time.Hour, time.Hour},
		{8 * 24 * time.Hour, 24 * time.Hour},
		// The final look-up is on time, not a day late.
		{OutcomeWindow - 2*time.Hour, 2 * time.Hour},
	} {
		now := since.Add(tc.age)
		if got := nextOutcomeCheck(since, now).Sub(now); got != tc.want {
			t.Fatalf("at %v: next in %v, want %v", tc.age, got, tc.want)
		}
	}
}
