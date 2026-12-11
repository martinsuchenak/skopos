package prefs

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Record is what distil_record answers a distil run: the person's captured
// prompts in the workspace over the period, their gate decisions there, and
// the preferences they already have (every state: a dismissed one is not
// proposed again from the same evidence).
type Record struct {
	Person      string        `json:"person"`
	WorkspaceID string        `json:"workspace_id"`
	From        time.Time     `json:"from"`
	To          time.Time     `json:"to"`
	Captures    []CaptureView `json:"captures"`
	Decisions   []Decision    `json:"decisions"`
	Preferences []Preference  `json:"preferences"`
	// Groups: the groups holding the workspace, for a group scope.
	Groups []GroupView `json:"groups"`
}

// CaptureView is one prompt as the person typed it, with the end of the
// agent's message it answered. Evidence id: capture:<id>.
type CaptureView struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Branch  string    `json:"branch,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Prompt  string    `json:"prompt"`
	Context string    `json:"context,omitempty"`
}

// Decision is one gate decision of the person. Evidence id: decision:<id>.
type Decision struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Action    string    `json:"action"`
	ItemID    string    `json:"item_id"`
	ItemTitle string    `json:"item_title,omitempty"`
	Notes     string    `json:"notes,omitempty"`
}

type GroupView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// distilRun is the calling distil run, or ErrNotDistilRun.
func distilRun(ctx context.Context) (*auth.RunIdentity, error) {
	p := auth.PrincipalFromContext(ctx)
	if p == nil || p.Run == nil || p.Run.Stage != runs.StageDistil {
		return nil, ErrNotDistilRun
	}
	return p.Run, nil
}

// Record is the distil_record tool.
func (s *Service) Record(ctx context.Context) (*Record, error) {
	run, err := distilRun(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.distilOf(ctx, s.db, run.ItemID)
	if err != nil {
		return nil, err
	}
	if d.ws != run.WorkspaceID {
		return nil, ErrNotDistilRun
	}
	r := &Record{Person: d.person, WorkspaceID: d.ws, From: d.from, To: d.to,
		Captures: []CaptureView{}, Decisions: []Decision{}, Groups: []GroupView{}}
	if r.Captures, err = s.captures(ctx, s.db, d); err != nil {
		return nil, err
	}
	if r.Decisions, err = s.decisions(ctx, s.db, d); err != nil {
		return nil, err
	}
	gs, err := s.groups.GroupsContaining(ctx, d.ws)
	if err != nil {
		return nil, err
	}
	scopes := []any{d.person, "workspace:" + d.ws}
	marks := "?"
	for _, g := range gs {
		r.Groups = append(r.Groups, GroupView{ID: g.ID, Name: g.Name})
		scopes = append(scopes, "group:"+g.ID)
		marks += ", ?"
	}
	// The person's own, and what applies in the workspace whoever's it is.
	if r.Preferences, err = s.read(ctx, `WHERE p.person = ? OR COALESCE(NULLIF(u.scope, ''), p.scope) IN (`+marks+`)`, scopes...); err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Service) captures(ctx context.Context, q querier, d *distil) ([]CaptureView, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, captured_ms, branch, agent, prompt, context FROM captures
		WHERE person = ? AND workspace_id = ? AND captured_ms >= ? AND captured_ms < ?
		ORDER BY captured_ms DESC LIMIT ?`, d.person, d.ws, d.from.UnixMilli(), d.to.UnixMilli(), maxCaptures)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []CaptureView{}
	for rows.Next() {
		var c CaptureView
		var ms int64
		if err := rows.Scan(&c.ID, &ms, &c.Branch, &c.Agent, &c.Prompt, &c.Context); err != nil {
			return nil, err
		}
		c.At = time.UnixMilli(ms).UTC()
		c.Prompt = cut(c.Prompt, promptCut)
		if len(c.Context) > contextCut {
			c.Context = "…" + c.Context[len(c.Context)-contextCut:]
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// decisions are the person's audited gate decisions in the workspace over
// the period: made with a key that names them, on their behalf through a
// delegate key, or with the root key when they are its owner.
func (s *Service) decisions(ctx context.Context, q querier, d *distil) ([]Decision, error) {
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(decisionActions)), ", ")
	args := []any{d.ws, dbtime.Format(d.from), dbtime.Format(d.to)}
	for _, a := range decisionActions {
		args = append(args, a)
	}
	owner := 0
	if d.person == s.rootPerson() {
		owner = 1
	}
	args = append(args, d.person, d.person, owner, maxDecisions)
	rows, err := q.QueryContext(ctx, `
		SELECT a.id, a.created_at, a.action, a.entity_id, COALESCE((SELECT i.title FROM inbox_items i WHERE i.id = a.entity_id), ''), a.notes
		FROM audit_log a
		WHERE a.workspace_id = ? AND a.created_at >= ? AND a.created_at < ? AND a.action IN (`+marks+`)
		  AND ((a.actor_key_id IN (SELECT id FROM api_keys WHERE person = ?) AND a.on_behalf_of = '')
		       OR a.on_behalf_of = ?
		       OR (? = 1 AND COALESCE(a.actor_key_id, '') = '' AND a.actor = 'root'))
		ORDER BY a.created_at DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Decision{}
	for rows.Next() {
		var dc Decision
		var at string
		if err := rows.Scan(&dc.ID, &at, &dc.Action, &dc.ItemID, &dc.ItemTitle, &dc.Notes); err != nil {
			return nil, err
		}
		dc.At, _ = dbtime.Parse(at)
		dc.Notes = cut(dc.Notes, promptCut)
		out = append(out, dc)
	}
	return out, rows.Err()
}

// groupsIn is the set of "group:<id>" scopes holding ws (members and
// pattern matches), read through q — the recorder's transaction, the same
// rule as the pipeline's GroupsContaining.
func groupsIn(ctx context.Context, q querier, ws string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT g.id, '' FROM workspace_groups g JOIN workspace_group_members m ON m.group_id = g.id WHERE m.workspace_id = ?
		UNION ALL
		SELECT g.id, p.pattern FROM workspace_groups g JOIN workspace_group_patterns p ON p.group_id = g.id`, ws)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id, pattern string
		if err := rows.Scan(&id, &pattern); err != nil {
			return nil, err
		}
		if pattern != "" {
			if ok, err := path.Match(pattern, ws); err != nil || !ok {
				continue
			}
		}
		out["group:"+id] = true
	}
	return out, rows.Err()
}

func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// Result is what a distil run answers.
type Result struct {
	Summary    string      `json:"summary"`
	Candidates []Candidate `json:"candidates"`
}

type Candidate struct {
	Text          string   `json:"text"`
	Scope         string   `json:"scope"`
	Kind          string   `json:"kind"`
	Evidence      []string `json:"evidence"`
	SameAs        string   `json:"same_as"`
	ConflictsWith string   `json:"conflicts_with"`
}

// maxCandidates bounds what one distil records.
const maxCandidates = 20

// RecordWatch stores a distil run's candidates inside the run report's
// transaction (runs.WatchRecorder's signature). What it cannot keep is left
// out and noted on the distil, never an error: evidence must be the
// person's own captures and decisions in the period, a scope personal, the
// workspace or one of its groups, and the text guidance, not a grant.
func (s *Service) RecordWatch(ctx context.Context, tx *sql.Tx, run *runs.Run, raw json.RawMessage, now time.Time) error {
	d, err := s.distilOf(ctx, tx, run.ItemID)
	if err != nil {
		return nil // not a distil's item: nothing to record
	}
	var res Result
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &res)
	}
	caps, err := s.captures(ctx, tx, d)
	if err != nil {
		return err
	}
	decs, err := s.decisions(ctx, tx, d)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, c := range caps {
		known["capture:"+c.ID] = true
	}
	for _, dc := range decs {
		known["decision:"+dc.ID] = true
	}
	groups, err := groupsIn(ctx, tx, d.ws)
	if err != nil {
		return err
	}
	var notes []string
	kept := 0
	for i, c := range res.Candidates {
		if i >= maxCandidates {
			notes = append(notes, fmt.Sprintf("%d candidates past %d left out", len(res.Candidates)-maxCandidates, maxCandidates))
			break
		}
		text, err := checkText(c.Text)
		if err != nil {
			notes = append(notes, fmt.Sprintf("candidate %d: %v", i+1, err))
			continue
		}
		var ev []string
		for _, e := range c.Evidence {
			e = strings.TrimSpace(e)
			if known[e] && len(ev) < MaxEvidence {
				ev = append(ev, e)
			}
		}
		if len(ev) == 0 {
			notes = append(notes, fmt.Sprintf("candidate %d: no evidence from the period's captures or decisions", i+1))
			continue
		}
		scope := strings.TrimSpace(c.Scope)
		switch {
		case scope == "workspace" || scope == "workspace:"+d.ws:
			scope = "workspace:" + d.ws
		case groups[scope]:
		default:
			scope = ScopePersonal
		}
		var dup int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM preferences WHERE person = ? AND text = ?`, d.person, text).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			continue
		}
		evJSON, _ := json.Marshal(ev)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO preferences (id, person, workspace_id, run_id, scope, kind, text, evidence, same_as, conflicts_with, created_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?,
				COALESCE((SELECT id FROM preferences WHERE id = ? AND person = ?), ''),
				COALESCE((SELECT id FROM preferences WHERE id = ?), ''), ?)`,
			ids.New(), d.person, d.ws, run.ID, scope, normKind(c.Kind), text, string(evJSON),
			strings.TrimSpace(c.SameAs), d.person, strings.TrimSpace(c.ConflictsWith), now.UnixMilli()); err != nil {
			return err
		}
		kept++
	}
	note := fmt.Sprintf("%d candidates recorded", kept)
	if len(notes) > 0 {
		note += "; " + strings.Join(notes, "; ")
	}
	_, err = tx.ExecContext(ctx, `UPDATE distil_runs SET notes = ? WHERE item_id = ?`, cut(note, 2000), d.item)
	return err
}
