package prefs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/captures"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/runs"
	"github.com/martinsuchenak/skopos/internal/textcut"
)

// Groups resolves workspace groups (the pipeline's storage).
type Groups interface {
	GroupsContaining(ctx context.Context, ws string) ([]pipeline.GroupRef, error)
	GroupWorkspaces(ctx context.Context, groupID string) ([]string, error)
}

// Queuer queues a run (the runs service).
type Queuer interface {
	Queue(ctx context.Context, in runs.QueueInput) (*runs.Run, error)
}

// Settings resolves a workspace's watcher settings and runner (the
// pipeline service): the distil runs with the watcher's runner and budget.
type Settings interface {
	Watch(ctx context.Context, ws string) (*pipeline.WatchSettings, string, error)
}

// AuditRecorder writes audit entries (internal/audit).
type AuditRecorder interface {
	Record(ctx context.Context, input audit.RecordInput) error
}

type Service struct {
	db       *sql.DB
	groups   Groups
	runs     Queuer
	settings Settings
	audit    AuditRecorder
	now      func() time.Time
	owner    string
}

func NewService(db *sql.DB, groups Groups, q Queuer, settings Settings) *Service {
	return &Service{db: db, groups: groups, runs: q, settings: settings, now: time.Now}
}

// SetAuditRecorder installs the audit sink.
func (s *Service) SetAuditRecorder(a AuditRecorder) { s.audit = a }

func (s *Service) record(ctx context.Context, in audit.RecordInput) {
	if s.audit == nil {
		return
	}
	if err := s.audit.Record(ctx, in); err != nil {
		slog.Warn("prefs: audit entry failed", "action", in.Action, "err", err)
	}
}

// grantRe and the checks in grantProblem refuse text that would act as a
// grant: a preference is guidance, never a tool, command, host or secret.
var grantRe = regexp.MustCompile(`(?i)\b(allow|permit|grant|enable)\b[^.]{0,60}\b(tools?|commands?|hosts?|domains?|network|sandbox|permissions?|credentials?|tokens?|keys?|secrets?)\b`)

// grantProblem says why text cannot be a preference, or "".
func grantProblem(text string) string {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "http://") || strings.Contains(low, "https://"):
		return "it names an address"
	case strings.Contains(text, "Bash(") || strings.Contains(text, "mcp__"):
		return "it names a tool permission"
	case captures.Mask(text) != text:
		return "it holds what reads as a credential"
	case grantRe.MatchString(text):
		return "it asks for a tool, command, host or credential: that is a config change, not a preference"
	}
	return ""
}

// checkText trims and checks a preference's text.
func checkText(text string) (string, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return "", fmt.Errorf("%w: the text is empty", ErrInvalidInput)
	case len(text) > MaxText:
		return "", fmt.Errorf("%w: the text is longer than %d bytes", ErrInvalidInput, MaxText)
	}
	if why := grantProblem(text); why != "" {
		return "", fmt.Errorf("%w: not a preference: %s", ErrInvalidInput, why)
	}
	return text, nil
}

func normKind(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	if slices.Contains(Kinds, k) {
		return k
	}
	return "practice"
}

const columns = `p.id, p.person, p.workspace_id, p.run_id, p.scope, p.kind, p.text, p.evidence, p.same_as, p.conflicts_with, p.created_ms,
	u.kind, u.scope, u.text, u.actor, u.via, u.note, u.created_ms,
	(SELECT COUNT(*) FROM preference_repeats r WHERE r.preference_id = p.id)`

const from = `FROM preferences p
	LEFT JOIN preference_updates u ON u.id = (
		SELECT id FROM preference_updates WHERE preference_id = p.id ORDER BY created_ms DESC, rowid DESC LIMIT 1)`

func (s *Service) read(ctx context.Context, where string, args ...any) ([]Preference, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` `+from+` `+where+` ORDER BY p.created_ms DESC, p.rowid DESC LIMIT `+fmt.Sprint(maxList), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Preference{}
	for rows.Next() {
		var p Preference
		var ev string
		var ms int64
		var uKind, uScope, uText, uActor, uVia, uNote sql.NullString
		var uMS sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Person, &p.WorkspaceID, &p.RunID, &p.Scope, &p.Kind, &p.Text, &ev, &p.SameAs, &p.ConflictsWith, &ms,
			&uKind, &uScope, &uText, &uActor, &uVia, &uNote, &uMS, &p.Repeats); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ev), &p.Evidence)
		if p.Evidence == nil {
			p.Evidence = []string{}
		}
		p.CreatedAt = time.UnixMilli(ms).UTC()
		p.State = StateCandidate
		if uKind.Valid {
			p.State = uKind.String
			p.Decision = &Update{Kind: uKind.String, Scope: uScope.String, Text: uText.String, Actor: uActor.String,
				Via: uVia.String, Note: uNote.String, CreatedAt: time.UnixMilli(uMS.Int64).UTC()}
			// A confirm's scope and text are what apply.
			if uKind.String == StateConfirmed {
				if uScope.String != "" {
					p.Scope = uScope.String
				}
				if uText.String != "" {
					p.Text = uText.String
				}
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) get(ctx context.Context, id string) (*Preference, error) {
	ps, err := s.read(ctx, `WHERE p.id = ?`, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if len(ps) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return &ps[0], nil
}

// notAgent refuses run tokens and worker keys: no agent reads or decides a
// preference through these endpoints.
func notAgent(p *auth.Principal) error {
	if p != nil && (p.Run != nil || p.Worker) {
		return fmt.Errorf("%w: preferences are decided by people, not by runs or workers", ErrForbidden)
	}
	return nil
}

// scopeWorkspaces is the workspaces a scope covers ("" for personal).
func (s *Service) scopeWorkspaces(ctx context.Context, scope string) ([]string, error) {
	switch {
	case scope == ScopePersonal:
		return nil, nil
	case strings.HasPrefix(scope, "workspace:"):
		return []string{strings.TrimPrefix(scope, "workspace:")}, nil
	case strings.HasPrefix(scope, "group:"):
		ws, err := s.groups.GroupWorkspaces(ctx, strings.TrimPrefix(scope, "group:"))
		if err != nil {
			return nil, err
		}
		if len(ws) == 0 {
			return nil, fmt.Errorf("%w: the group holds no workspace", ErrInvalidInput)
		}
		return ws, nil
	}
	return nil, fmt.Errorf("%w: scope is personal, workspace:<id> or group:<id>, not %q", ErrInvalidInput, scope)
}

// mayDecideScope: who confirms or retires a preference of a scope. A
// personal one: its own person only. A workspace's: an approver of it. A
// group's: an approver of every workspace in it (root passes).
func (s *Service) mayDecideScope(ctx context.Context, pref *Preference, scope string) error {
	p := auth.PrincipalFromContext(ctx)
	if err := notAgent(p); err != nil {
		return err
	}
	if scope == ScopePersonal {
		person, err := captures.PersonOf(p)
		if err != nil {
			return err
		}
		if person != pref.Person {
			return fmt.Errorf("%w: only %s confirms their own preferences", ErrForbidden, pref.Person)
		}
		return nil
	}
	wss, err := s.scopeWorkspaces(ctx, scope)
	if err != nil {
		return err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return err
	}
	for _, ws := range wss {
		if err := auth.RequireWorkspace(ctx, ws); err != nil {
			return err
		}
	}
	return nil
}

// canRead: the person, root, and those who may decide its scope.
func (s *Service) canRead(ctx context.Context, pref *Preference) bool {
	p := auth.PrincipalFromContext(ctx)
	if p == nil || notAgent(p) != nil {
		return false
	}
	if p.Root {
		return true
	}
	if person, err := captures.PersonOf(p); err == nil && person == pref.Person {
		return true
	}
	return pref.Scope != ScopePersonal && s.mayDecideScope(ctx, pref, pref.Scope) == nil
}

// Filter narrows a list.
type Filter struct {
	WorkspaceID string
	Person      string
	State       string
}

// List returns the preferences the caller may read, newest first.
func (s *Service) List(ctx context.Context, f Filter) ([]Preference, error) {
	if err := notAgent(auth.PrincipalFromContext(ctx)); err != nil {
		return nil, err
	}
	var conds []string
	var args []any
	if ws := strings.TrimSpace(f.WorkspaceID); ws != "" {
		conds = append(conds, "p.workspace_id = ?")
		args = append(args, ws)
	}
	if person := strings.TrimSpace(f.Person); person != "" {
		conds = append(conds, "p.person = ?")
		args = append(args, person)
	}
	switch st := strings.TrimSpace(f.State); st {
	case "":
	case StateCandidate:
		conds = append(conds, "u.kind IS NULL")
	case StateConfirmed, StateDismissed, StateRetired:
		conds = append(conds, "u.kind = ?")
		args = append(args, st)
	default:
		return nil, fmt.Errorf("%w: state is candidate, confirmed, dismissed or retired", ErrInvalidInput)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	all, err := s.read(ctx, where, args...)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for i := range all {
		if s.canRead(ctx, &all[i]) {
			out = append(out, all[i])
		}
	}
	return out, nil
}

// ConfirmInput: the scope and text that apply ("" = the candidate's).
type ConfirmInput struct {
	Scope string `json:"scope"`
	Text  string `json:"text"`
	Note  string `json:"note"`
}

// Confirm makes a candidate apply. Its scope may be personal, its own
// workspace, or a group holding that workspace.
func (s *Service) Confirm(ctx context.Context, id string, in ConfirmInput, via string) (*Preference, error) {
	pref, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.canRead(ctx, pref) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if pref.State != StateCandidate {
		return nil, fmt.Errorf("%w: the preference is %s", ErrConflict, pref.State)
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = pref.Scope
	}
	if err := s.scopeFits(ctx, pref, scope); err != nil {
		return nil, err
	}
	text := pref.Text
	if strings.TrimSpace(in.Text) != "" {
		if text, err = checkText(in.Text); err != nil {
			return nil, err
		}
	}
	if err := s.mayDecideScope(ctx, pref, scope); err != nil {
		return nil, err
	}
	if err := s.decide(ctx, pref, StateConfirmed, scope, text, in.Note, via); err != nil {
		return nil, err
	}
	return s.get(ctx, pref.ID)
}

// scopeFits: a preference may apply to its person, its own workspace or a
// group holding that workspace — where its evidence came from.
func (s *Service) scopeFits(ctx context.Context, pref *Preference, scope string) error {
	switch {
	case scope == ScopePersonal, scope == "workspace:"+pref.WorkspaceID:
		return nil
	case strings.HasPrefix(scope, "group:"):
		gs, err := s.groups.GroupsContaining(ctx, pref.WorkspaceID)
		if err != nil {
			return err
		}
		for _, g := range gs {
			if "group:"+g.ID == scope {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: scope is personal, workspace:%s or a group holding that workspace", ErrInvalidInput, pref.WorkspaceID)
}

// Dismiss turns a candidate down: its person, or whoever may decide its
// scope.
func (s *Service) Dismiss(ctx context.Context, id, note, via string) (*Preference, error) {
	pref, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.canRead(ctx, pref) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if pref.State != StateCandidate {
		return nil, fmt.Errorf("%w: the preference is %s", ErrConflict, pref.State)
	}
	if err := s.ownOrScope(ctx, pref); err != nil {
		return nil, err
	}
	if err := s.decide(ctx, pref, StateDismissed, "", "", note, via); err != nil {
		return nil, err
	}
	return s.get(ctx, pref.ID)
}

// Retire stops a confirmed preference applying.
func (s *Service) Retire(ctx context.Context, id, note, via string) (*Preference, error) {
	pref, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.canRead(ctx, pref) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if pref.State != StateConfirmed {
		return nil, fmt.Errorf("%w: only a confirmed preference is retired; this one is %s", ErrConflict, pref.State)
	}
	if err := s.ownOrScope(ctx, pref); err != nil {
		return nil, err
	}
	if err := s.decide(ctx, pref, StateRetired, "", "", note, via); err != nil {
		return nil, err
	}
	return s.get(ctx, pref.ID)
}

// ownOrScope: the preference's person, or whoever may decide its scope.
func (s *Service) ownOrScope(ctx context.Context, pref *Preference) error {
	p := auth.PrincipalFromContext(ctx)
	if err := notAgent(p); err != nil {
		return err
	}
	// Its person decides their own candidate, and retires what applies to
	// them alone; once confirmed for a workspace or a group it is the
	// approvers' there.
	if person, err := captures.PersonOf(p); err == nil && person == pref.Person &&
		(pref.State == StateCandidate || pref.Scope == ScopePersonal) {
		return nil
	}
	return s.mayDecideScope(ctx, pref, pref.Scope)
}

// decide records an update, once per state (a second decision on the same
// state loses), with an audit entry.
func (s *Service) decide(ctx context.Context, pref *Preference, kind, scope, text, note, via string) error {
	actor, _ := auth.Actor(ctx)
	note = textcut.Truncate(strings.TrimSpace(note), 1000)
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO preference_updates (id, preference_id, kind, scope, text, actor, via, note, created_ms)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE COALESCE((SELECT kind FROM preference_updates WHERE preference_id = ? ORDER BY created_ms DESC, rowid DESC LIMIT 1), '') = ?`,
		ids.New(), pref.ID, kind, scope, text, actor, via, note, s.now().UnixMilli(), pref.ID, stateKey(pref.State))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: the preference was decided meanwhile", ErrConflict)
	}
	notes := fmt.Sprintf("%s %s preference of %s", kind, pref.Kind, pref.Person)
	if scope != "" {
		notes += " for " + scope
	}
	s.record(ctx, audit.RecordInput{WorkspaceID: pref.WorkspaceID, EntityType: "preference", EntityID: pref.ID,
		Action: auditAction[kind], Via: via, Notes: notes})
	return nil
}

var auditAction = map[string]string{
	StateConfirmed: "preference.confirm",
	StateDismissed: "preference.dismiss",
	StateRetired:   "preference.retire",
}

// stateKey is the newest update's kind for a state ("" for a candidate).
func stateKey(state string) string {
	if state == StateCandidate {
		return ""
	}
	return state
}

// Applying is what applies to a person's work in a workspace, most
// specific first: the workspace's, its groups', then the person's own;
// within each, those resting on more evidence first.
func (s *Service) Applying(ctx context.Context, person, ws string) ([]Applied, error) {
	scopes := []string{}
	if ws != "" {
		scopes = append(scopes, "workspace:"+ws)
		gs, err := s.groups.GroupsContaining(ctx, ws)
		if err != nil {
			return nil, err
		}
		for _, g := range gs {
			scopes = append(scopes, "group:"+g.ID)
		}
	}
	// A confirm records the scope that applies (decide), so the update's
	// scope is the one to match.
	where := `WHERE u.kind = 'confirmed' AND ((u.scope = 'personal' AND p.person = ?)`
	args := []any{person}
	if len(scopes) > 0 {
		where += ` OR u.scope IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(scopes)), ", ") + `)`
		for _, sc := range scopes {
			args = append(args, sc)
		}
	}
	all, err := s.read(ctx, where+`)`, args...)
	if err != nil {
		return nil, err
	}
	rank := func(p *Preference) int {
		if p.Scope == ScopePersonal {
			return len(scopes)
		}
		return slices.Index(scopes, p.Scope)
	}
	var keep []Preference
	for i := range all {
		p := &all[i]
		if (p.Scope == ScopePersonal && person != "" && p.Person == person) || (p.Scope != ScopePersonal && slices.Contains(scopes, p.Scope)) {
			keep = append(keep, *p)
		}
	}
	sort.SliceStable(keep, func(i, j int) bool {
		ri, rj := rank(&keep[i]), rank(&keep[j])
		if ri != rj {
			return ri < rj
		}
		return len(keep[i].Evidence) > len(keep[j].Evidence)
	})
	out := make([]Applied, 0, len(keep))
	for _, p := range keep {
		out = append(out, Applied{ID: p.ID, Scope: p.Scope, Kind: p.Kind, Text: p.Text})
	}
	return out, nil
}

// RunPreferences is what a pipeline run's agent is handed: what applies to
// the item's person in the workspace, rendered, with a revision naming the
// preferences (nil when none apply).
func (s *Service) RunPreferences(ctx context.Context, ws, itemID string) (*runs.RunPreferences, error) {
	var person string
	if err := s.db.QueryRowContext(ctx, `SELECT person FROM inbox_items WHERE id = ?`, itemID).Scan(&person); err != nil {
		return nil, err
	}
	ps, err := s.Applying(ctx, person, ws)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	text, shown := Markdown(ps, MaxAgentBytes)
	h := sha256.New()
	for _, p := range ps[:shown] {
		h.Write([]byte(p.ID + "\n"))
	}
	return &runs.RunPreferences{Text: text, Count: shown, Rev: hex.EncodeToString(h.Sum(nil))[:16]}, nil
}

// Markdown renders preferences for an agent, at most max bytes; it says
// how many were left out.
func Markdown(ps []Applied, max int) (string, int) {
	if len(ps) == 0 {
		return "", 0
	}
	var b strings.Builder
	shown := 0
	for _, p := range ps {
		line := "- " + strings.ReplaceAll(p.Text, "\n", " ") + "\n"
		if b.Len()+len(line) > max {
			break
		}
		b.WriteString(line)
		shown++
	}
	if shown < len(ps) {
		fmt.Fprintf(&b, "(%d more not shown)\n", len(ps)-shown)
	}
	return b.String(), shown
}
