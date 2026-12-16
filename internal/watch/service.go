package watch

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// Items reads and creates inbox items (the inbox service).
type Items interface {
	ReadItem(ctx context.Context, id string) (*inbox.Item, error)
	CreateItem(ctx context.Context, input inbox.CreateInput) (*inbox.Item, error)
}

// Queuer queues a run (the runs service).
type Queuer interface {
	Queue(ctx context.Context, in runs.QueueInput) (*runs.Run, error)
}

// Settings resolves a workspace's watcher settings and runner (the
// pipeline service).
type Settings interface {
	Watch(ctx context.Context, ws string) (*pipeline.WatchSettings, string, error)
}

// AuditRecorder writes audit entries (internal/audit).
type AuditRecorder interface {
	Record(ctx context.Context, input audit.RecordInput) error
}

// Service is the watcher's server side.
type Service struct {
	db       *sql.DB
	items    Items
	runs     Queuer
	settings Settings
	audit    AuditRecorder
	now      func() time.Time
	// Reads for the watch tools (tools.go).
	reads Reads
	// digest sends the weekly digest of open proposals (digest.go).
	digest DigestNotifier
	// What a proposal's value is applied through (apply.go).
	configs ConfigStore
	pipes   PipelineStore
	// setup: the pipeline's part in a workspace's first setup (setup.go).
	setup SetupSource
}

func NewService(db *sql.DB, items Items, q Queuer, settings Settings) *Service {
	return &Service{db: db, items: items, runs: q, settings: settings, now: time.Now}
}

// SetAuditRecorder installs the audit sink.
func (s *Service) SetAuditRecorder(a AuditRecorder) { s.audit = a }

func (s *Service) record(ctx context.Context, in audit.RecordInput) {
	if s.audit == nil {
		return
	}
	if err := s.audit.Record(ctx, in); err != nil {
		slog.Warn("watch: audit entry failed", "action", in.Action, "err", err)
	}
}

func closed(st inbox.Status) bool { return st == inbox.StatusDone || st == inbox.StatusDiscarded }

// RunNow queues a watch of a closed item by hand (approver). The mode and
// the day's budget do not apply; runner "" = the workspace's (watch.runner,
// else its first review runner).
func (s *Service) RunNow(ctx context.Context, itemID, runner, via string) (*runs.Run, error) {
	item, err := s.items.ReadItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	if err := auth.RequireWorkspace(ctx, item.WorkspaceID); err != nil {
		return nil, err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	if !closed(item.Status) {
		return nil, fmt.Errorf("%w: the watcher reads closed items; this one is %s", ErrInvalidInput, item.Status)
	}
	// A hidden item (a week's watch, a person's distil) is not work to
	// watch, and a distil's record is its person's alone.
	if item.Kind != "" {
		return nil, fmt.Errorf("%w: the watcher reads work items; this one is a %s item", ErrInvalidInput, item.Kind)
	}
	runner = strings.TrimSpace(runner)
	if runner == "" {
		if _, runner, err = s.settings.Watch(ctx, item.WorkspaceID); err != nil {
			return nil, err
		}
	}
	if runner == "" {
		return nil, fmt.Errorf("%w: no runner for the watch: name one, or set watch.runner or a review runner", ErrInvalidInput)
	}
	run, err := s.runs.Queue(ctx, runs.QueueInput{WorkspaceID: item.WorkspaceID, ItemID: item.ID, Stage: runs.StageWatch, Runner: runner})
	if err != nil {
		if errors.Is(err, runs.ErrDuplicateActive) {
			return nil, fmt.Errorf("%w: a watch of this item is already queued or running", ErrConflict)
		}
		return nil, err
	}
	s.record(ctx, audit.RecordInput{WorkspaceID: item.WorkspaceID, EntityType: "inbox_item", EntityID: item.ID,
		Action: "watch.run", Via: via, Notes: "watch queued by hand on " + runner + " (run " + run.ID + ")"})
	return run, nil
}

// ForItem is everything the watcher has on an item (its readers).
func (s *Service) ForItem(ctx context.Context, itemID string) (*ItemView, error) {
	item, err := s.items.ReadItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	v := &ItemView{ItemID: item.ID, Runs: []WatchRun{}, Observations: []Observation{}, Proposals: []Proposal{}}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, status, runner, result_summary, fail_reason, cost_usd, created_at
		FROM runs WHERE item_id = ? AND stage = ? ORDER BY created_at DESC, id DESC`, item.ID, runs.StageWatch)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r WatchRun
		var cost sql.NullFloat64
		var created string
		if err := rows.Scan(&r.ID, &r.Status, &r.Runner, &r.Summary, &r.FailReason, &cost, &created); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if cost.Valid {
			r.CostUSD = &cost.Float64
		}
		r.CreatedAt, _ = dbtime.Parse(created)
		v.Runs = append(v.Runs, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if v.Observations, err = s.observations(ctx, `WHERE item_id = ?`, item.ID); err != nil {
		return nil, err
	}
	if v.Proposals, err = s.proposals(ctx, `WHERE p.item_id = ?`, item.ID); err != nil {
		return nil, err
	}
	_ = s.db.QueryRowContext(ctx, `SELECT reason FROM watch_skips WHERE item_id = ?`, item.ID).Scan(&v.Skipped)
	_ = s.db.QueryRowContext(ctx, `SELECT skipped FROM watch_outcomes WHERE item_id = ?`, item.ID).Scan(&v.OutcomeSkipped)
	return v, nil
}

func (s *Service) observations(ctx context.Context, where string, args ...any) ([]Observation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, item_id, run_id, kind, text, evidence, created_ms FROM watch_observations `+where+` ORDER BY created_ms, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Observation{}
	for rows.Next() {
		var o Observation
		var ev string
		var ms int64
		if err := rows.Scan(&o.ID, &o.ItemID, &o.RunID, &o.Kind, &o.Text, &ev, &ms); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ev), &o.Evidence)
		o.CreatedAt = time.UnixMilli(ms).UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}

// maxRead bounds one read of proposals (the newest): a list, the stats, a
// digest or a history search never reads a workspace's whole past.
const maxRead = 2000

// proposals reads proposals with their state (the newest update) and the
// later proposals that repeat them, newest first, at most maxRead.
func (s *Service) proposals(ctx context.Context, where string, args ...any) ([]Proposal, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.workspace_id, p.item_id, p.run_id, p.target, p.name, p.change, p.why, p.evidence, p.same_as, p.created_ms, p.value, p.base,
			u.kind, u.actor, u.via, u.note, u.result, u.applied, u.created_ms,
			(SELECT group_concat(r.id) FROM watch_proposals r WHERE r.same_as = p.id),
			COALESCE((SELECT i.title FROM inbox_items i WHERE i.id = p.item_id), '')
		FROM watch_proposals p
		LEFT JOIN watch_proposal_updates u ON u.id = (
			SELECT id FROM watch_proposal_updates WHERE proposal_id = p.id ORDER BY created_ms DESC, rowid DESC LIMIT 1)
		`+where+` ORDER BY p.created_ms DESC, p.rowid DESC LIMIT `+fmt.Sprint(maxRead), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Proposal{}
	for rows.Next() {
		var p Proposal
		var ev string
		var ms int64
		var uKind, uActor, uVia, uNote, uResult, uApplied, repeats sql.NullString
		var uMS sql.NullInt64
		var value, base string
		if err := rows.Scan(&p.ID, &p.WorkspaceID, &p.ItemID, &p.RunID, &p.Target, &p.Name, &p.Change, &p.Why, &ev, &p.SameAs, &ms, &value, &base,
			&uKind, &uActor, &uVia, &uNote, &uResult, &uApplied, &uMS, &repeats, &p.ItemTitle); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ev), &p.Evidence)
		if value != "" {
			p.Value = json.RawMessage(value)
		}
		if base != "" {
			p.Base = json.RawMessage(base)
		}
		p.CreatedAt = time.UnixMilli(ms).UTC()
		p.State = StateOpen
		if uKind.Valid {
			p.State = uKind.String
			p.Decision = &Update{Kind: uKind.String, Actor: uActor.String, Via: uVia.String, Note: uNote.String,
				Result: uResult.String, CreatedAt: time.UnixMilli(uMS.Int64).UTC()}
			if uApplied.String != "" {
				p.Decision.Applied = json.RawMessage(uApplied.String)
				p.Decision.Edited = !bytes.Equal(p.Decision.Applied, p.Value)
			}
		}
		if repeats.String != "" {
			p.Repeats = strings.Split(repeats.String, ",")
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// List returns a workspace's proposals, newest first; state "" = all.
func (s *Service) List(ctx context.Context, ws, state string) ([]Proposal, error) {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return nil, fmt.Errorf("%w: workspace_id is required", ErrInvalidInput)
	}
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	switch state {
	case "", StateOpen, StateAccepted, StateDismissed:
	default:
		return nil, fmt.Errorf("%w: state must be open, accepted or dismissed", ErrInvalidInput)
	}
	all, err := s.proposals(ctx, `WHERE p.workspace_id = ?`+notSetup, ws)
	if err != nil || state == "" {
		return all, err
	}
	out := []Proposal{}
	for _, p := range all {
		if p.State == state {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Service) proposal(ctx context.Context, id string) (*Proposal, error) {
	ps, err := s.proposals(ctx, `WHERE p.id = ?`, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if len(ps) == 0 {
		return nil, fmt.Errorf("%w: proposal %s", ErrNotFound, id)
	}
	p := ps[0]
	if err := auth.RequireWorkspaceQuiet(ctx, p.WorkspaceID); err != nil {
		return nil, fmt.Errorf("%w: proposal %s", ErrNotFound, id)
	}
	return &p, nil
}

// Accept takes a proposal (approver of its workspace). A repository
// proposal becomes an open inbox item (not queued: it is planned and
// approved like any other). A brief, config or pipeline proposal with a
// value is applied as the caller — their permission, the save's checks and
// audit entry — unless in.Apply says not to; without a value it is only
// marked, and the person makes the change.
func (s *Service) Accept(ctx context.Context, id, note, via string, in ApplyInput) (*Proposal, error) {
	return s.decide(ctx, id, StateAccepted, note, via, in)
}

// Dismiss sets a proposal aside (approver of its workspace).
func (s *Service) Dismiss(ctx context.Context, id, note, via string) (*Proposal, error) {
	return s.decide(ctx, id, StateDismissed, note, via, ApplyInput{})
}

func (s *Service) decide(ctx context.Context, id, kind, note, via string, in ApplyInput) (*Proposal, error) {
	p, err := s.proposal(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	if p.State != StateOpen {
		return nil, fmt.Errorf("%w: the proposal is %s already", ErrConflict, p.State)
	}
	var pv *Preview
	if kind == StateAccepted {
		// Checked before the decision is claimed: a change that would be
		// refused leaves the proposal open.
		if pv, err = s.prepareApply(ctx, p, in); err != nil {
			return nil, err
		}
	}
	note = clip(note, maxNote)
	actor, _ := auth.Actor(ctx)
	// The decision is claimed first, and only while the proposal has none:
	// two people deciding at once must not open two items or apply twice.
	updID := ids.New()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO watch_proposal_updates (id, proposal_id, kind, actor, via, note, result, created_ms)
		SELECT ?, ?, ?, ?, ?, ?, '', ?
		WHERE NOT EXISTS (SELECT 1 FROM watch_proposal_updates WHERE proposal_id = ?)`,
		updID, p.ID, kind, actor, via, note, s.now().UnixMilli(), p.ID)
	if err != nil {
		return nil, fmt.Errorf("recording the decision: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("%w: the proposal was decided meanwhile", ErrConflict)
	}
	// undo takes the decision back when nothing came of it: the proposal
	// stays open.
	undo := func() {
		if _, derr := s.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM watch_proposal_updates WHERE id = ?`, updID); derr != nil {
			slog.Warn("watch: undoing a failed accept", "proposal", p.ID, "err", derr)
		}
	}
	result := ""
	switch {
	case kind == StateAccepted && p.Target == TargetRepository:
		item, err := s.items.CreateItem(ctx, inbox.CreateInput{
			WorkspaceID: p.WorkspaceID, Title: itemTitle(p), Content: itemBrief(p, note), AuthorAgentID: "watcher",
		})
		if err != nil {
			undo()
			return nil, err
		}
		result = item.ID
	case pv != nil:
		if result, err = s.apply(ctx, p, pv, via); err != nil {
			undo()
			return nil, err
		}
	}
	if result != "" {
		applied := ""
		if pv != nil {
			applied = string(pv.Value)
		}
		if _, err := s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE watch_proposal_updates SET result = ?, applied = ? WHERE id = ?`, result, applied, updID); err != nil {
			slog.Warn("watch: recording what an accept became", "proposal", p.ID, "result", result, "err", err)
		}
	}
	// The same proposal made on other items (linked through same_as) is
	// one decision: its open copies are decided with it.
	copies := s.decideCopies(ctx, p, kind, actor, via)
	notes := fmt.Sprintf("%s proposal on item %s: %s %s", kind, p.ItemID, p.Target, p.Name)
	if copies > 0 {
		notes += fmt.Sprintf("; with %d open copies on other items", copies)
	}
	switch {
	case pv != nil:
		notes += "; applied (" + result + "): " + strings.Join(pv.Sets, ", ")
		if !bytes.Equal(pv.Value, p.Value) {
			notes += ", as edited"
		}
	case result != "":
		notes += "; became item " + result
	case kind == StateAccepted && p.Target != TargetRepository:
		notes += "; not applied"
	}
	if note != "" {
		notes += "; note: " + note
	}
	action := "watch.accept"
	if kind == StateDismissed {
		action = "watch.dismiss"
	}
	s.record(ctx, audit.RecordInput{WorkspaceID: p.WorkspaceID, EntityType: "watch_proposal", EntityID: p.ID, Action: action, Via: via, Notes: notes})
	return s.proposal(ctx, p.ID)
}

// decideCopies records the decision on the open proposals linked to p
// through same_as (either way, the whole chain), and says how many.
func (s *Service) decideCopies(ctx context.Context, p *Proposal, kind, actor, via string) int {
	rows, err := s.db.QueryContext(ctx, `
		WITH RECURSIVE up(id, same_as, depth) AS (
			SELECT id, same_as, 0 FROM watch_proposals WHERE id = ?
			UNION SELECT w.id, w.same_as, up.depth + 1 FROM watch_proposals w JOIN up ON w.id = up.same_as WHERE up.depth < 50
		),
		root AS (SELECT id FROM up ORDER BY depth DESC LIMIT 1),
		down(id, depth) AS (
			SELECT id, 0 FROM root
			UNION SELECT w.id, down.depth + 1 FROM watch_proposals w JOIN down ON w.same_as = down.id WHERE down.depth < 50
		)
		SELECT w.id FROM down JOIN watch_proposals w ON w.id = down.id
		WHERE w.id <> ? AND w.workspace_id = ?
		  AND NOT EXISTS (SELECT 1 FROM watch_proposal_updates u WHERE u.proposal_id = w.id)`, p.ID, p.ID, p.WorkspaceID)
	if err != nil {
		slog.Warn("watch: reading a proposal's copies", "proposal", p.ID, "err", err)
		return 0
	}
	var copyIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			copyIDs = append(copyIDs, id)
		}
	}
	_ = rows.Close()
	n := 0
	for _, id := range copyIDs {
		res, err := s.db.ExecContext(ctx, `
			INSERT INTO watch_proposal_updates (id, proposal_id, kind, actor, via, note, result, created_ms)
			SELECT ?, ?, ?, ?, ?, ?, '', ?
			WHERE NOT EXISTS (SELECT 1 FROM watch_proposal_updates WHERE proposal_id = ?)`,
			ids.New(), id, kind, actor, via, "with "+p.ID, s.now().UnixMilli(), id)
		if err != nil {
			slog.Warn("watch: deciding a proposal's copy", "proposal", id, "err", err)
			continue
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n
}

func itemTitle(p *Proposal) string {
	return oneLine("Watcher: "+p.Name+" — "+firstLine(p.Change), 120)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// itemBrief is the new item's brief: the change, why, and where it came
// from — text an agent wrote, so it says so.
func itemBrief(p *Proposal, note string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Proposed by the watcher for **%s**, after reading item %s (watch run %s). An agent wrote this proposal from the item's record: check it before you approve a plan for it.\n\n", p.Name, p.ItemID, p.RunID)
	fmt.Fprintf(&b, "### Change\n\n%s\n\n", p.Change)
	if p.Why != "" {
		fmt.Fprintf(&b, "### Why\n\n%s\n\n", p.Why)
	}
	if len(p.Evidence) > 0 {
		fmt.Fprintf(&b, "### Evidence\n\n")
		for _, e := range p.Evidence {
			fmt.Fprintf(&b, "- %s\n", e)
		}
		b.WriteString("\n")
	}
	if note != "" {
		fmt.Fprintf(&b, "### Note from the approver\n\n%s\n", note)
	}
	return b.String()
}
