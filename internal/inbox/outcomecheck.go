package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/rest"
)

// Outcome checks: the server hands the look-up of a signed-off item's pull
// request to any idle worker that serves the workspace and can reach its
// forge. Which items need one is derived (done, a pull request from its
// newest successful implementation, no outcome yet), so every way an item
// reaches done is covered and nothing has to be backfilled; outcome_checks
// only holds when the next look-up is due and who holds it.
const (
	// OutcomeWindow: how long after the sign-off a pull request is
	// watched. The first look-up past it is final: a pull request still
	// open is recorded as open.
	OutcomeWindow = 30 * 24 * time.Hour
	// outcomeEarly: looked up hourly this long after the sign-off, then
	// daily.
	outcomeEarly = 7 * 24 * time.Hour
	// outcomeLease: how long a worker holds a check it took.
	outcomeLease = 10 * time.Minute
	// outcomeParkAfter: failed look-ups in a row after which a check is
	// tried only daily, with the reason on the item.
	outcomeParkAfter = 5
	// OutcomeClaimMax: the most checks one claim hands out.
	OutcomeClaimMax = 5
	// outcomeGaveUp: next_ms of a check whose look-up still failed when
	// the window ended; never due again (the item keeps the reason).
	outcomeGaveUp = int64(1) << 62
)

// ErrCheckNotHeld: a result for a check the worker does not hold (another
// worker took it after the lease ran out, or the outcome is recorded).
var ErrCheckNotHeld = errors.New("this worker does not hold the item's outcome check")

// OutcomeCheck is one pull request look-up handed to a worker.
type OutcomeCheck struct {
	ItemID      string `json:"item_id"`
	WorkspaceID string `json:"workspace_id"`
	PRURL       string `json:"pr_url"`
	// SignedHead: the head the person signed off, for the record.
	SignedHead string `json:"signed_head,omitempty"`
	// Final: the watch window is over; an open pull request is recorded
	// as open.
	Final bool `json:"final"`
}

// OutcomeCheckState is how the look-up is going, carried by the item while
// no outcome is recorded.
type OutcomeCheckState struct {
	LastChecked *time.Time `json:"last_checked,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	// Parked: the look-up failed outcomeParkAfter times in a row and is
	// tried only daily now.
	Parked bool `json:"parked,omitempty"`
	// GaveUp: the window ended with the look-up still failing; it is not
	// tried again.
	GaveUp bool `json:"gave_up,omitempty"`
}

// OutcomeCheckResult is what a worker found.
type OutcomeCheckResult struct {
	// State: merged, closed or open; empty with Error set when the look-up
	// failed.
	State    string     `json:"state"`
	MergeSHA string     `json:"merge_sha"`
	HeadSHA  string     `json:"head_sha"`
	MergedAt *time.Time `json:"merged_at"`
	ClosedAt *time.Time `json:"closed_at"`
	Error    string     `json:"error"`
}

func outcomeCheckFrom(at sql.NullInt64, errText sql.NullString, tries, next sql.NullInt64) *OutcomeCheckState {
	if !at.Valid && !errText.Valid {
		return nil
	}
	st := &OutcomeCheckState{LastError: errText.String, Parked: tries.Int64 >= outcomeParkAfter, GaveUp: next.Int64 >= outcomeGaveUp}
	if at.Valid {
		t := time.UnixMilli(at.Int64).UTC()
		st.LastChecked = &t
	}
	if st.LastChecked == nil && st.LastError == "" {
		return nil // taken, never answered yet
	}
	return st
}

// nextOutcomeCheck: hourly in the first week after the sign-off, then
// daily, and never past the end of the window (the final look-up is on
// time).
func nextOutcomeCheck(since, now time.Time) time.Time {
	next := now.Add(time.Hour)
	if now.Sub(since) >= outcomeEarly {
		next = now.Add(24 * time.Hour)
	}
	if end := since.Add(OutcomeWindow); now.Before(end) && next.After(end) {
		next = end
	}
	return next
}

// requireWorkerKey: outcome checks are for worker keys (and root): they
// hand out the work of looking up pull requests with a worker's forge
// token, never to a run's token or a person's key.
func requireWorkerKey(ctx context.Context) error {
	if !auth.MayHoldRunSecrets(ctx) {
		return fmt.Errorf("%w: outcome checks are for worker keys (skopos key edit <id> --worker)", auth.ErrOutOfScope)
	}
	return nil
}

// ClaimOutcomeChecks hands the worker up to OutcomeClaimMax due checks in
// the workspaces it names that are in its key's scope, leased to it.
func (s *Service) ClaimOutcomeChecks(ctx context.Context, workerID string, workspaces []string) ([]OutcomeCheck, error) {
	if err := requireWorkerKey(ctx); err != nil {
		return nil, err
	}
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return nil, fmt.Errorf("%w: a worker id is required", ErrInvalidInput)
	}
	p := auth.PrincipalFromContext(ctx)
	var in []string
	for _, ws := range workspaces {
		if ws = strings.TrimSpace(ws); ws != "" && p.CanAccess(ws) {
			in = append(in, ws)
		}
	}
	if len(in) == 0 {
		return []OutcomeCheck{}, nil
	}
	keyID := ""
	if p != nil {
		keyID = p.KeyID
	}
	return s.store.ClaimOutcomeChecks(ctx, in, workerID, keyID, time.Now().UTC(), OutcomeClaimMax)
}

// ReportOutcomeCheck takes a worker's result for a check it holds: a merged
// or closed pull request (or an open one past the window) is recorded as
// the item's outcome; an open one is looked up again later; a failed
// look-up is counted, and parked after outcomeParkAfter in a row.
func (s *Service) ReportOutcomeCheck(ctx context.Context, workerID, itemID string, in OutcomeCheckResult) error {
	if err := requireWorkerKey(ctx); err != nil {
		return err
	}
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	keyID := ""
	if p := auth.PrincipalFromContext(ctx); p != nil {
		keyID = p.KeyID
	}
	held, err := s.store.OutcomeCheckHeld(ctx, itemID, strings.TrimSpace(workerID), keyID)
	if err != nil {
		return err
	}
	if !held {
		return ErrCheckNotHeld
	}
	item, err := s.store.GetItem(ctx, itemID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if item.Status != StatusDone || item.Outcome != nil {
		// Reopened, or recorded another way since: nothing to look up.
		return s.store.DropOutcomeCheck(ctx, itemID)
	}
	since := now
	if item.StatusSince != nil {
		since = *item.StatusSince
	}
	if msg := strings.TrimSpace(in.Error); msg != "" || in.State == "" {
		if msg == "" {
			msg = "the worker reported no state"
		}
		return s.store.FailOutcomeCheck(ctx, itemID, clipOutcome(msg, 500), now, outcomeParkAfter, now.Sub(since) >= OutcomeWindow)
	}
	final := now.Sub(since) >= OutcomeWindow
	switch in.State {
	case OutcomeMerged, OutcomeClosed:
	case OutcomeOpen:
		if !final {
			return s.store.RescheduleOutcomeCheck(ctx, itemID, nextOutcomeCheck(since, now), now)
		}
	default:
		return fmt.Errorf("%w: state must be merged, closed or open", ErrInvalidInput)
	}
	if _, err := s.RecordOutcome(ctx, itemID, OutcomeInput{
		State: in.State, PRURL: s.store.ItemPRURL(ctx, itemID), MergeSHA: in.MergeSHA, HeadSHA: in.HeadSHA,
		MergedAt: in.MergedAt, ClosedAt: in.ClosedAt, Reporter: workerID,
	}); err != nil {
		return err
	}
	return s.store.DropOutcomeCheck(ctx, itemID)
}

// prURLSQL: the pull request of the item's newest successful
// implementation (`i` is the item).
const prURLSQL = `(SELECT r.pr_url FROM runs r WHERE r.item_id = i.id AND r.stage = 'implement' AND r.status = 'succeeded' AND r.pr_url != '' ORDER BY r.created_at DESC LIMIT 1)`

// ClaimOutcomeChecks implements Store.ClaimOutcomeChecks: due checks (no
// row yet, or next_ms and the lease passed), oldest due first, leased in
// the same transaction.
func (s *Storage) ClaimOutcomeChecks(ctx context.Context, workspaces []string, workerID, keyID string, now time.Time, limit int) ([]OutcomeCheck, error) {
	out := []OutcomeCheck{}
	err := s.RunInTx(ctx, func(st Store) error {
		tx := st.(*Storage).db
		args := []any{}
		marks := make([]string, len(workspaces))
		for i, ws := range workspaces {
			marks[i] = "?"
			args = append(args, ws)
		}
		nowMS := now.UnixMilli()
		args = append(args, nowMS, nowMS, limit)
		rows, err := tx.QueryContext(ctx, `
			SELECT i.id, i.workspace_id, `+prURLSQL+` AS pr,
				(SELECT a.subject FROM approvals a WHERE a.item_id = i.id AND a.gate = 'review' AND a.decision = 'approved' ORDER BY a.created_at DESC LIMIT 1),
				COALESCE(i.status_since_ms, 0)
			FROM inbox_items i
			LEFT JOIN item_outcomes o ON o.item_id = i.id
			LEFT JOIN outcome_checks c ON c.item_id = i.id
			WHERE i.status = 'done' AND o.item_id IS NULL AND i.workspace_id IN (`+strings.Join(marks, ",")+`)
				AND COALESCE(c.next_ms, 0) <= ? AND COALESCE(c.lease_ms, 0) <= ?
				AND `+prURLSQL+` IS NOT NULL
			ORDER BY COALESCE(c.next_ms, 0), i.id
			LIMIT ?`, args...)
		if err != nil {
			return fmt.Errorf("reading due outcome checks: %w", err)
		}
		for rows.Next() {
			var c OutcomeCheck
			var signed sql.NullString
			var since int64
			if err := rows.Scan(&c.ItemID, &c.WorkspaceID, &c.PRURL, &signed, &since); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scanning an outcome check: %w", err)
			}
			c.SignedHead = signed.String
			c.Final = since > 0 && now.Sub(time.UnixMilli(since)) >= OutcomeWindow
			out = append(out, c)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading due outcome checks: %w", err)
		}
		for _, c := range out {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO outcome_checks (item_id, lease_ms, worker_id, key_id) VALUES (?, ?, ?, ?)
				ON CONFLICT (item_id) DO UPDATE SET lease_ms = excluded.lease_ms, worker_id = excluded.worker_id, key_id = excluded.key_id`,
				c.ItemID, now.Add(outcomeLease).UnixMilli(), workerID, keyID); err != nil {
				return fmt.Errorf("leasing an outcome check: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// OutcomeCheckHeld implements Store.OutcomeCheckHeld: the check was last
// handed to this worker under this key. A lease that ran out still counts
// while nobody else took the check: the answer is as good as ever.
func (s *Storage) OutcomeCheckHeld(ctx context.Context, itemID, workerID, keyID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outcome_checks WHERE item_id = ? AND worker_id = ? AND key_id = ? AND worker_id != ''`,
		itemID, workerID, keyID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("reading the outcome check: %w", err)
	}
	return n == 1, nil
}

// RescheduleOutcomeCheck implements Store.RescheduleOutcomeCheck: an open
// pull request, looked up again at next.
func (s *Storage) RescheduleOutcomeCheck(ctx context.Context, itemID string, next, checked time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outcome_checks SET next_ms = ?, lease_ms = 0, worker_id = '', key_id = '', tries = 0, last_error = '', last_checked_ms = ? WHERE item_id = ?`,
		next.UnixMilli(), checked.UnixMilli(), itemID)
	if err != nil {
		return fmt.Errorf("rescheduling the outcome check: %w", err)
	}
	return nil
}

// FailOutcomeCheck implements Store.FailOutcomeCheck: a failed look-up,
// tried again in an hour, or daily once it failed parkAfter times in a row;
// past the window (final) a parked one is given up: never due again, the
// reason stays on the item.
func (s *Storage) FailOutcomeCheck(ctx context.Context, itemID, reason string, now time.Time, parkAfter int, final bool) error {
	parked := now.Add(24 * time.Hour).UnixMilli()
	if final {
		parked = outcomeGaveUp
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE outcome_checks SET tries = tries + 1, last_error = ?, lease_ms = 0, worker_id = '', key_id = '',
			next_ms = CASE WHEN tries + 1 >= ? THEN ? ELSE ? END
		WHERE item_id = ?`,
		reason, parkAfter, parked, now.Add(time.Hour).UnixMilli(), itemID)
	if err != nil {
		return fmt.Errorf("recording the failed outcome check: %w", err)
	}
	return nil
}

// DropOutcomeCheck implements Store.DropOutcomeCheck.
func (s *Storage) DropOutcomeCheck(ctx context.Context, itemID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM outcome_checks WHERE item_id = ?`, itemID); err != nil {
		return fmt.Errorf("dropping the outcome check: %w", err)
	}
	return nil
}

// ItemPRURL implements Store.ItemPRURL: the pull request the item's newest
// successful implementation opened or reused ("" = none).
func (s *Storage) ItemPRURL(ctx context.Context, itemID string) string {
	var u sql.NullString
	_ = s.db.QueryRowContext(ctx, `SELECT `+prURLSQL+` FROM inbox_items i WHERE i.id = ?`, itemID).Scan(&u)
	return u.String
}

// ClaimOutcomeChecks handles POST /api/workers/{id}/outcome-checks: the
// due look-ups of pull requests in the workspaces the worker names.
func (h *Handler) ClaimOutcomeChecks(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		rest.RespondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var in struct {
		Workspaces []string `json:"workspaces"`
	}
	if err := rest.DecodeJSON(w, r, &in); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	checks, err := h.service.ClaimOutcomeChecks(r.Context(), r.PathValue("id"), in.Workspaces)
	if err != nil {
		h.respondTransition(w, nil, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"checks": checks})
}

// ReportOutcomeCheck handles POST /api/workers/{id}/outcome-checks/{item}:
// what the worker found for a check it holds.
func (h *Handler) ReportOutcomeCheck(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		rest.RespondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var in OutcomeCheckResult
	if err := rest.DecodeJSON(w, r, &in); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.service.ReportOutcomeCheck(r.Context(), r.PathValue("id"), r.PathValue("item"), in); err != nil {
		if errors.Is(err, ErrCheckNotHeld) {
			rest.RespondError(w, http.StatusConflict, err.Error())
			return
		}
		h.respondTransition(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
