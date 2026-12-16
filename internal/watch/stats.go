package watch

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// Stats is how the watcher is doing in a workspace, from the records only:
// what became of its proposals (acceptance) and whether the friction an
// accepted proposal addressed came back (recurrence: later proposals that
// name it in same_as).
type Stats struct {
	WorkspaceID string          `json:"workspace_id"`
	Acceptance  []AcceptanceRow `json:"acceptance"`
	Recurrence  []Recurrence    `json:"recurrence"`
	// Watches, CostUSD: the watch runs that finished and what all watch
	// runs cost.
	Watches int     `json:"watches"`
	CostUSD float64 `json:"cost_usd"`
}

// AcceptanceRow counts proposals by target and runner.
type AcceptanceRow struct {
	Target    string `json:"target"`
	Runner    string `json:"runner"`
	Accepted  int    `json:"accepted"`
	Dismissed int    `json:"dismissed"`
	Open      int    `json:"open"`
}

// Recurrence is an accepted proposal and the proposals made after it was
// accepted that say the same.
type Recurrence struct {
	ProposalID string    `json:"proposal_id"`
	ItemID     string    `json:"item_id"`
	Target     string    `json:"target"`
	Name       string    `json:"name"`
	AcceptedAt time.Time `json:"accepted_at"`
	Result     string    `json:"result,omitempty"`
	// After: later proposals repeating it, and the items they were made on.
	After      int      `json:"after"`
	AfterItems []string `json:"after_items"`
}

// Stats reads a workspace's watcher numbers (anyone who reads the
// workspace).
func (s *Service) Stats(ctx context.Context, ws string) (*Stats, error) {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return nil, fmt.Errorf("%w: workspace_id is required", ErrInvalidInput)
	}
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	out := &Stats{WorkspaceID: ws, Acceptance: []AcceptanceRow{}, Recurrence: []Recurrence{}}
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.target, COALESCE(r.runner, ''),
			SUM(COALESCE(u.kind, '') = 'accepted'), SUM(COALESCE(u.kind, '') = 'dismissed'), SUM(u.kind IS NULL)
		FROM watch_proposals p
		LEFT JOIN runs r ON r.id = p.run_id
		LEFT JOIN watch_proposal_updates u ON u.id = (
			SELECT id FROM watch_proposal_updates WHERE proposal_id = p.id ORDER BY created_ms DESC, rowid DESC LIMIT 1)
		WHERE p.workspace_id = ?`+notSetup+`
		GROUP BY p.target, COALESCE(r.runner, '')
		ORDER BY p.target, 2`, ws)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a AcceptanceRow
		if err := rows.Scan(&a.Target, &a.Runner, &a.Accepted, &a.Dismissed, &a.Open); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out.Acceptance = append(out.Acceptance, a)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	all, err := s.proposals(ctx, `WHERE p.workspace_id = ?`+notSetup, ws)
	if err != nil {
		return nil, err
	}
	out.Recurrence = recurrence(all)
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(status = 'succeeded'), 0), COALESCE(SUM(cost_usd), 0)
		FROM runs WHERE workspace_id = ? AND stage = ?`, ws, runs.StageWatch).Scan(&out.Watches, &out.CostUSD)
	return out, err
}

// recurrence is one row per group of proposals (a proposal and the copies
// linked to it through same_as) that holds an accepted one: when it was
// first accepted, and the copies made after that — the friction came back.
// Newest acceptance first, at most 200.
func recurrence(all []Proposal) []Recurrence {
	members := map[string][]*Proposal{}
	var roots []string
	rootOf := rootFinder(all)
	for i := range all {
		r := rootOf(&all[i])
		if _, ok := members[r]; !ok {
			roots = append(roots, r)
		}
		members[r] = append(members[r], &all[i])
	}
	out := []Recurrence{}
	for _, r := range roots {
		// The first acceptance a person made: copies decided with it
		// (decideCopies notes "with <id>") share its time and stand behind it.
		copyNote := map[string]bool{}
		for _, p := range members[r] {
			copyNote["with "+p.ID] = true
		}
		var first *Proposal
		for _, p := range members[r] {
			if p.State != StateAccepted || p.Decision == nil || copyNote[p.Decision.Note] {
				continue
			}
			if first == nil || p.Decision.CreatedAt.Before(first.Decision.CreatedAt) {
				first = p
			}
		}
		if first == nil {
			continue
		}
		rec := Recurrence{ProposalID: first.ID, ItemID: first.ItemID, Target: first.Target, Name: first.Name,
			AcceptedAt: first.Decision.CreatedAt, Result: first.Decision.Result, AfterItems: []string{}}
		seen := map[string]bool{}
		for _, p := range members[r] {
			if p.CreatedAt.After(first.Decision.CreatedAt) {
				rec.After++
				if !seen[p.ItemID] {
					seen[p.ItemID] = true
					rec.AfterItems = append(rec.AfterItems, p.ItemID)
				}
			}
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AcceptedAt.After(out[j].AcceptedAt) })
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

// rootFinder gives, for a proposal of all, the id of the first proposal its
// same_as chain names within all: the group it belongs to.
func rootFinder(all []Proposal) func(*Proposal) string {
	byID := make(map[string]*Proposal, len(all))
	for i := range all {
		byID[all[i].ID] = &all[i]
	}
	return func(p *Proposal) string {
		cur := p
		for n := 0; cur.SameAs != "" && n < 50; n++ {
			next, ok := byID[cur.SameAs]
			if !ok {
				break
			}
			cur = next
		}
		return cur.ID
	}
}

// MaxBaselineMonths bounds the baseline's reach.
const MaxBaselineMonths = 24

// Month is one month of a workspace's closed items: what they took, before
// and after the watcher's proposals landed. Items count in the month they
// closed (UTC), and only those that went through the pipeline.
type Month struct {
	Month      string  `json:"month"` // 2026-12
	Items      int     `json:"items"`
	Done       int     `json:"done"`
	Discarded  int     `json:"discarded"`
	Stops      int     `json:"stops"`      // a person resumed a stopped item (inbox.retry)
	SendBacks  int     `json:"send_backs"` // changes requested at a gate
	Questions  int     `json:"questions"`  // questions the agents asked
	FailedRuns int     `json:"failed_runs"`
	CostUSD    float64 `json:"cost_usd"` // the pipeline's runs, watches left out
	PerItem    float64 `json:"cost_per_item"`
	WatchUSD   float64 `json:"watch_cost_usd"`
}

// Baseline is the workspace's months, newest first (roadmap 7): the plain
// numbers the watcher's proposals are meant to move.
func (s *Service) Baseline(ctx context.Context, ws string, months int) ([]Month, error) {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return nil, fmt.Errorf("%w: workspace_id is required", ErrInvalidInput)
	}
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	if months <= 0 {
		months = 6
	}
	if months > MaxBaselineMonths {
		months = MaxBaselineMonths
	}
	now := s.now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -(months - 1), 0)
	rows, err := s.db.QueryContext(ctx, `
		WITH closed AS (
			SELECT i.id, i.status, strftime('%Y-%m', i.status_since_ms / 1000, 'unixepoch') AS month
			FROM inbox_items i
			WHERE i.kind = '' AND i.workspace_id = ? AND i.status IN ('done', 'discarded') AND i.status_since_ms >= ?
			  AND EXISTS (SELECT 1 FROM runs r WHERE r.item_id = i.id AND r.stage NOT IN ('watch', 'second_opinion'))
		)
		SELECT c.month, COUNT(*), SUM(c.status = 'done'), SUM(c.status = 'discarded'),
			COALESCE(SUM((SELECT COUNT(*) FROM audit_log a WHERE a.entity_type = 'inbox_item' AND a.entity_id = c.id AND a.action = 'inbox.retry')), 0),
			COALESCE(SUM((SELECT COUNT(*) FROM audit_log a WHERE a.entity_type = 'inbox_item' AND a.entity_id = c.id AND a.action = 'inbox.request_changes')), 0),
			COALESCE(SUM((SELECT COUNT(*) FROM questions q WHERE q.item_id = c.id)), 0),
			COALESCE(SUM((SELECT COUNT(*) FROM runs r WHERE r.item_id = c.id AND r.status = 'failed' AND r.stage <> 'watch')), 0),
			COALESCE(SUM((SELECT SUM(r.cost_usd) FROM runs r WHERE r.item_id = c.id AND r.stage <> 'watch')), 0),
			COALESCE(SUM((SELECT SUM(r.cost_usd) FROM runs r WHERE r.item_id = c.id AND r.stage = 'watch')), 0)
		FROM closed c
		GROUP BY c.month
		ORDER BY c.month DESC`, ws, start.UnixMilli())
	if err != nil {
		return nil, err
	}
	out := []Month{}
	for rows.Next() {
		var m Month
		if err := rows.Scan(&m.Month, &m.Items, &m.Done, &m.Discarded, &m.Stops, &m.SendBacks, &m.Questions, &m.FailedRuns, &m.CostUSD, &m.WatchUSD); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if m.Items > 0 {
			m.PerItem = m.CostUSD / float64(m.Items)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	// Weekly watches are carried by a hidden item no month counts: their
	// cost goes to the month their period ended in.
	rows, err = s.db.QueryContext(ctx, `
		SELECT strftime('%Y-%m', w.to_ms / 1000, 'unixepoch'), COALESCE(SUM(r.cost_usd), 0)
		FROM watch_periods w JOIN runs r ON r.item_id = w.item_id AND r.stage = 'watch'
		WHERE w.workspace_id = ? AND w.to_ms >= ?
		GROUP BY 1`, ws, start.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var month string
		var cost float64
		if err := rows.Scan(&month, &cost); err != nil {
			return nil, err
		}
		for i := range out {
			if out[i].Month == month {
				out[i].WatchUSD += cost
			}
		}
	}
	return out, rows.Err()
}
