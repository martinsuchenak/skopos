// Package captures records the operator's own words in hands-on agent
// sessions: every prompt the prompt hook sends (`skopos capture hook`),
// with the agent's message it answered. Captures are the raw evidence for
// the operator's brain (preferences distilled from corrections and
// confirmed by the person); nothing in skopos acts on them yet.
//
// A capture belongs to a person — the key's `person`, or the server's
// owner for root — and is readable by that person and by root only.
// Credential-like text is masked before it is stored (Mask). Run tokens
// and worker keys may not capture: only a person's own words count.
package captures

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/ids"
)

// Limits on what one capture keeps.
const (
	MaxPrompt  = 32 << 10 // bytes of the prompt kept; more is cut with a marker
	MaxContext = 2 << 10  // bytes of the agent's message kept (its end)
	maxField   = 200      // workspace, branch, session, agent, host
	MaxList    = 500
	// DefaultDays: how long captures are kept (cleanup.captures_days).
	DefaultDays = 90
)

// RootPerson is root's person when the server names no owner.
const RootPerson = "root"

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("capture not found")
	// ErrDuplicate: a prompt with that source_id is recorded already.
	ErrDuplicate = errors.New("duplicate")
	// ErrNoPerson: the caller is not a person (a run, a worker, an
	// internal caller) or its key names none.
	ErrNoPerson  = errors.New("no person")
	ErrForbidden = errors.New("forbidden")
)

// Capture is one prompt as the operator typed it.
type Capture struct {
	ID          string    `json:"id"`
	Person      string    `json:"person"`
	KeyID       string    `json:"key_id"`
	WorkspaceID string    `json:"workspace_id"`
	Branch      string    `json:"branch"`
	SessionID   string    `json:"session_id"`
	Agent       string    `json:"agent"`
	Host        string    `json:"host"`
	Prompt      string    `json:"prompt"`
	Context     string    `json:"context"`
	CapturedAt  time.Time `json:"captured_at"`
}

// Input is what the hook sends.
type Input struct {
	WorkspaceID string `json:"workspace_id"`
	Branch      string `json:"branch"`
	SessionID   string `json:"session_id"`
	Agent       string `json:"agent"`
	Host        string `json:"host"`
	Prompt      string `json:"prompt"`
	// Context: the agent's message the prompt answered (its end is kept).
	Context string `json:"context"`
	// SourceID names the prompt in its agent's own session (a message id)
	// when it is sent after the session (skopos capture transcript): sent
	// again, it is not recorded twice. "" for the prompt hook.
	SourceID string `json:"source_id,omitempty"`
	// CapturedAt: when the prompt was typed, for one sent after the
	// session; zero = now. Kept only within the last maxBackdate.
	CapturedAt time.Time `json:"captured_at,omitzero"`
}

// maxBackdate bounds a capture's own time: a transcript sent later keeps
// its prompts' times, but nothing older than a distil reads.
const maxBackdate = 30 * 24 * time.Hour

// Filter narrows a list. Person "" = the caller's own.
type Filter struct {
	Person      string
	WorkspaceID string
	Since       time.Time
	Limit       int
}

type Service struct {
	db  *sql.DB
	now func() time.Time
}

func NewService(db *sql.DB) *Service { return &Service{db: db, now: time.Now} }

// PersonOf is who the caller is as a person (its key's person, root's
// owner), or ErrNoPerson for a run, a worker key, an internal caller or a
// key that names none. Preferences use the same rule.
func PersonOf(p *auth.Principal) (string, error) { return personOf(p) }

// personOf is who the caller is, or ErrNoPerson.
func personOf(p *auth.Principal) (string, error) {
	switch {
	case p == nil:
		return "", fmt.Errorf("%w: captures need a person's key", ErrNoPerson)
	case p.Run != nil:
		return "", fmt.Errorf("%w: a run's token cannot capture (only a person's own words count)", ErrNoPerson)
	case p.Worker:
		return "", fmt.Errorf("%w: a worker key cannot capture (only a person's own words count)", ErrNoPerson)
	case p.Person != "":
		return p.Person, nil
	case p.Root:
		return RootPerson, nil
	default:
		return "", fmt.Errorf("%w: this key names no person (skopos key edit %s --person <name>)", ErrNoPerson, p.KeyID)
	}
}

// Capture records one prompt for the caller's person.
func (s *Service) Capture(ctx context.Context, in Input) (*Capture, error) {
	p := auth.PrincipalFromContext(ctx)
	person, err := personOf(p)
	if err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("%w: prompt is empty", ErrInvalidInput)
	}
	fields := []*string{&in.WorkspaceID, &in.Branch, &in.SessionID, &in.Agent, &in.Host, &in.SourceID}
	for _, f := range fields {
		*f = strings.TrimSpace(*f)
		if len(*f) > maxField || strings.ContainsAny(*f, "\r\n") {
			return nil, fmt.Errorf("%w: workspace, branch, session, agent, host and source are one line of at most %d bytes", ErrInvalidInput, maxField)
		}
	}
	if in.WorkspaceID != "" && !p.CanAccess(in.WorkspaceID) {
		return nil, fmt.Errorf("%w: workspace %s is outside this key's scope", ErrForbidden, in.WorkspaceID)
	}
	c := Capture{
		ID:          ids.New(),
		Person:      person,
		KeyID:       p.KeyID,
		WorkspaceID: in.WorkspaceID,
		Branch:      in.Branch,
		SessionID:   in.SessionID,
		Agent:       in.Agent,
		Host:        in.Host,
		// Masked before cut: a cut through a credential would leave a
		// piece too short to read as one.
		Prompt:     head(Mask(prompt), MaxPrompt),
		Context:    tail(Mask(strings.TrimSpace(in.Context)), MaxContext),
		CapturedAt: s.now().UTC().Truncate(time.Millisecond),
	}
	now := c.CapturedAt
	if !in.CapturedAt.IsZero() {
		at := in.CapturedAt.UTC().Truncate(time.Millisecond)
		if at.Before(now.Add(-maxBackdate)) || at.After(now.Add(5*time.Minute)) {
			return nil, fmt.Errorf("%w: captured_at is more than 30 days back or in the future", ErrInvalidInput)
		}
		if at.Before(now) {
			c.CapturedAt = at
		}
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO captures (id, person, key_id, workspace_id, branch, session_id, agent, host, prompt, context, captured_ms, source_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`,
		c.ID, c.Person, c.KeyID, c.WorkspaceID, c.Branch, c.SessionID, c.Agent, c.Host, c.Prompt, c.Context, c.CapturedAt.UnixMilli(), in.SourceID)
	if err != nil {
		return nil, fmt.Errorf("recording capture: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("%w: this prompt was captured already", ErrDuplicate)
	}
	return &c, nil
}

// readPerson is whose captures the caller may read: its own, or anyone's
// for root.
func readPerson(p *auth.Principal, asked string) (string, error) {
	own, err := personOf(p)
	if err != nil {
		return "", err
	}
	asked = strings.TrimSpace(asked)
	if asked == "" || asked == own {
		return own, nil
	}
	if !p.Root {
		return "", fmt.Errorf("%w: only root reads another person's captures", ErrForbidden)
	}
	return asked, nil
}

// List returns a person's captures, newest first.
func (s *Service) List(ctx context.Context, f Filter) ([]Capture, error) {
	person, err := readPerson(auth.PrincipalFromContext(ctx), f.Person)
	if err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > MaxList {
		f.Limit = MaxList
	}
	q := `SELECT id, person, key_id, workspace_id, branch, session_id, agent, host, prompt, context, captured_ms
		FROM captures WHERE person = ?`
	args := []any{person}
	if f.WorkspaceID != "" {
		q += ` AND workspace_id = ?`
		args = append(args, f.WorkspaceID)
	}
	if !f.Since.IsZero() {
		q += ` AND captured_ms >= ?`
		args = append(args, f.Since.UnixMilli())
	}
	q += ` ORDER BY captured_ms DESC, id DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("listing captures: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Capture{}
	for rows.Next() {
		var c Capture
		var ms int64
		if err := rows.Scan(&c.ID, &c.Person, &c.KeyID, &c.WorkspaceID, &c.Branch, &c.SessionID, &c.Agent, &c.Host, &c.Prompt, &c.Context, &ms); err != nil {
			return nil, err
		}
		c.CapturedAt = time.UnixMilli(ms).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// Delete removes one capture of the caller's (root: anyone's).
func (s *Service) Delete(ctx context.Context, id string) error {
	p := auth.PrincipalFromContext(ctx)
	own, err := personOf(p)
	if err != nil {
		return err
	}
	q, args := `DELETE FROM captures WHERE id = ? AND person = ?`, []any{id, own}
	if p.Root {
		q, args = `DELETE FROM captures WHERE id = ?`, []any{id}
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("deleting capture: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound // someone else's reads the same as none
	}
	return nil
}

// Forget removes every capture of a person (the caller's own; root may name
// another) and returns how many.
func (s *Service) Forget(ctx context.Context, person string) (int64, error) {
	person, err := readPerson(auth.PrincipalFromContext(ctx), person)
	if err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM captures WHERE person = ?`, person)
	if err != nil {
		return 0, fmt.Errorf("deleting captures: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Prune deletes captures taken before cutoff, in batches.
func Prune(ctx context.Context, db *sql.DB, cutoff time.Time) (int64, error) {
	var total int64
	for {
		res, err := db.ExecContext(ctx, `DELETE FROM captures WHERE id IN (SELECT id FROM captures WHERE captured_ms < ? LIMIT 1000)`, cutoff.UnixMilli())
		if err != nil {
			return total, fmt.Errorf("deleting old captures: %w", err)
		}
		n, _ := res.RowsAffected()
		total += n
		if n < 1000 {
			return total, nil
		}
	}
}

const cutMark = "\n[… cut]"

// head keeps the first max bytes (on a rune boundary).
func head(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + cutMark
}

// tail keeps the last max bytes (on a rune boundary): the end of an
// agent's message is what the next prompt answers.
func tail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	for !utf8.ValidString(s) {
		s = s[1:]
	}
	return "[… cut]\n" + s
}
