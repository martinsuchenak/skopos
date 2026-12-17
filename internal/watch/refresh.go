package watch

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// Refreshing proposals made without a value (a brief, config or pipeline
// proposal from before proposals carried the change): the item is watched
// again, and the watch is asked (watch_record's to_value) to propose each
// one again with its value, naming the old one in same_as. Accepting the
// new one then decides the old one with it (decideCopies).

// maxRefresh bounds the watches one refresh queues.
const maxRefresh = 50

// toValueWhere narrows a proposals query to open brief, config and
// pipeline proposals without a value, made by a watch that never saw the
// settings (no watch_seen row: before proposals could carry the change),
// that no later proposal repeats yet, on a closed work item. A repeat
// answers it even without a value: the watch had none the settings can
// express, and asking again would only add copies.
const toValueWhere = ` AND p.target IN ('brief', 'config', 'pipeline') AND p.value = '' AND p.run_id <> '' AND u.kind IS NULL
	AND NOT EXISTS (SELECT 1 FROM watch_seen ws WHERE ws.run_id = p.run_id)
	AND NOT EXISTS (SELECT 1 FROM watch_proposals q WHERE q.same_as = p.id)
	AND EXISTS (SELECT 1 FROM inbox_items i WHERE i.id = p.item_id AND i.kind = '' AND i.status IN ('done', 'discarded'))`

// toValue is an item's proposals a watch is asked to give a value.
func (s *Service) toValue(ctx context.Context, itemID string) ([]Proposal, error) {
	return s.proposals(ctx, `WHERE p.item_id = ?`+toValueWhere, itemID)
}

// RefreshItem is an item whose proposals a refresh would give a value.
type RefreshItem struct {
	ItemID    string `json:"item_id"`
	ItemTitle string `json:"item_title"`
	// Proposals: how many of its open proposals have no value.
	Proposals int `json:"proposals"`
	// Watching: a watch of the item is queued or running now; a refresh
	// leaves it alone.
	Watching bool `json:"watching,omitempty"`
}

// RefreshResult is what a refresh queued, and what it left and why.
type RefreshResult struct {
	Queued  []RefreshRun  `json:"queued"`
	Skipped []RefreshSkip `json:"skipped"`
}

// RefreshRun is a watch a refresh queued.
type RefreshRun struct {
	ItemID string `json:"item_id"`
	RunID  string `json:"run_id"`
}

// RefreshSkip is an item a refresh did not watch.
type RefreshSkip struct {
	ItemID string `json:"item_id"`
	Reason string `json:"reason"`
}

// RefreshList lists the workspace's items with open proposals that have no
// value (any key with the workspace in scope).
func (s *Service) RefreshList(ctx context.Context, ws string) ([]RefreshItem, error) {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return nil, fmt.Errorf("%w: workspace_id is required", ErrInvalidInput)
	}
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	ps, err := s.proposals(ctx, `WHERE p.workspace_id = ?`+notSetup+toValueWhere, ws)
	if err != nil {
		return nil, err
	}
	out := []RefreshItem{}
	at := map[string]int{}
	// proposals reads newest first: the item with the newest proposal
	// comes first.
	for _, p := range ps {
		i, ok := at[p.ItemID]
		if !ok {
			i = len(out)
			at[p.ItemID] = i
			out = append(out, RefreshItem{ItemID: p.ItemID, ItemTitle: p.ItemTitle})
		}
		out[i].Proposals++
	}
	for i := range out {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE item_id = ? AND stage = ? AND status IN ('queued', 'claimed', 'running', 'paused')`,
			out[i].ItemID, runs.StageWatch).Scan(&n); err != nil {
			return nil, err
		}
		out[i].Watching = n > 0
	}
	return out, nil
}

// Refresh watches again each item RefreshList names (approver of the
// workspace), at most maxRefresh, on runner or the workspace's watch
// runner. Each watch is queued and audited as a watch by hand.
func (s *Service) Refresh(ctx context.Context, ws, runner, via string) (*RefreshResult, error) {
	items, err := s.RefreshList(ctx, ws)
	if err != nil {
		return nil, err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	res := &RefreshResult{Queued: []RefreshRun{}, Skipped: []RefreshSkip{}}
	for _, it := range items {
		switch {
		case it.Watching:
			res.Skipped = append(res.Skipped, RefreshSkip{ItemID: it.ItemID, Reason: "a watch of the item is queued or running"})
			continue
		case len(res.Queued) >= maxRefresh:
			res.Skipped = append(res.Skipped, RefreshSkip{ItemID: it.ItemID, Reason: fmt.Sprintf("over %d watches in one refresh: refresh again after these finish", maxRefresh)})
			continue
		}
		run, err := s.RunNow(ctx, it.ItemID, runner, via)
		switch {
		case errors.Is(err, ErrConflict):
			res.Skipped = append(res.Skipped, RefreshSkip{ItemID: it.ItemID, Reason: "a watch of the item is queued or running"})
		case err != nil && len(res.Queued) == 0:
			// The first refusal (no runner, a policy) would refuse them all.
			return nil, err
		case err != nil:
			res.Skipped = append(res.Skipped, RefreshSkip{ItemID: it.ItemID, Reason: err.Error()})
		default:
			res.Queued = append(res.Queued, RefreshRun{ItemID: it.ItemID, RunID: run.ID})
		}
	}
	if len(res.Queued) > 0 {
		s.record(ctx, audit.RecordInput{WorkspaceID: ws, EntityType: "workspace", EntityID: ws, Action: "watch.refresh", Via: via,
			Notes: fmt.Sprintf("items watched again to give their proposals a value: %d queued, %d left", len(res.Queued), len(res.Skipped))})
	}
	return res, nil
}
