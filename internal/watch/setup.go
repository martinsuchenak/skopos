package watch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/repoprobe"
	"github.com/martinsuchenak/skopos/internal/wsconfig"
)

// A workspace's first setup: its config proposed from the repository (the
// repository probe, run by a worker that has a clone or sent from a
// person's checkout) and its pipeline proposed from what the fleet offers.
// The proposals live on a hidden item per workspace (inbox.KindSetup), are
// accepted and applied like the watcher's (apply.go) — only these may give
// a workspace its first config of its own — and are not the watcher's: the
// Watcher view, its numbers and its digest leave them out.

// SetupSource is the pipeline service's part in a setup.
type SetupSource interface {
	SetupInputFor(ctx context.Context, ws string, testing []string) (pipeline.SetupInput, error)
	SetUp(ctx context.Context, ws string) (bool, error)
}

// SetSetupSource wires the pipeline's setup choices.
func (s *Service) SetSetupSource(src SetupSource) { s.setup = src }

// notSetup leaves setup proposals out of what the watcher counts and lists.
const notSetup = ` AND p.item_id NOT IN (SELECT id FROM inbox_items WHERE kind = 'setup')`

// Probe sources.
const (
	ProbeWorker = "worker"
	ProbeSent   = "sent"
)

// setupLease: how long a worker holds a probe it was handed.
const setupLease = 10 * time.Minute

// SetupView is a workspace's setup: whether it is set up, the proposals,
// and what they came from.
type SetupView struct {
	WorkspaceID string `json:"workspace_id"`
	// SetUp: the workspace has a config (its own or a group's) or a
	// pipeline stage set for it.
	SetUp bool `json:"set_up"`
	// Managed: it has a config of its own.
	Managed bool   `json:"managed"`
	ItemID  string `json:"item_id,omitempty"`
	// The repository probe the config proposals came from.
	Probe       *repoprobe.Proposal `json:"probe,omitempty"`
	ProbeSource string              `json:"probe_source,omitempty"`
	ProbedAt    *time.Time          `json:"probed_at,omitempty"`
	// ProbeWaiting: no probe yet and a worker serving the workspace will
	// be asked for one.
	ProbeError string     `json:"probe_error,omitempty"`
	Notes      []string   `json:"notes"`
	Proposals  []Proposal `json:"proposals"`
	// Grants: per proposal, the fields it sets that run commands or widen
	// what an agent may use. Such a proposal is applied on its own, never
	// with others (Apply ticked).
	Grants map[string][]string `json:"grants"`
}

func (s *Service) setupReady() error {
	if s.setup == nil || s.configs == nil || s.pipes == nil {
		return fmt.Errorf("%w: setup is not available on this server", ErrInvalidInput)
	}
	return nil
}

// setUp reports whether ws is set up, and whether it is managed (internal).
func (s *Service) setUp(ctx context.Context, ws string) (setUp, managed bool, err error) {
	ctx = internal(ctx)
	v, err := s.configs.Get(ctx, wsconfig.KindWorkspace, ws)
	if err != nil {
		return false, false, err
	}
	if v.Effective != nil {
		managed = v.Effective.Managed
		setUp = managed || len(v.Effective.Sources) > 0
	}
	if !setUp {
		if setUp, err = s.setup.SetUp(ctx, ws); err != nil {
			return false, false, err
		}
	}
	return setUp, managed, nil
}

// Setup reads a workspace's setup (any key with the workspace in scope).
func (s *Service) Setup(ctx context.Context, ws string) (*SetupView, error) {
	ws = strings.TrimSpace(ws)
	if err := s.setupReady(); err != nil {
		return nil, err
	}
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	return s.setupView(ctx, ws)
}

func (s *Service) setupView(ctx context.Context, ws string) (*SetupView, error) {
	v := &SetupView{WorkspaceID: ws, Notes: []string{}, Proposals: []Proposal{}, Grants: map[string][]string{}}
	var err error
	if v.SetUp, v.Managed, err = s.setUp(ctx, ws); err != nil {
		return nil, err
	}
	var probe, notes string
	var probeMS int64
	err = s.db.QueryRowContext(ctx, `SELECT item_id, probe, probe_source, probe_ms, probe_error, notes FROM watch_setups WHERE workspace_id = ?`, ws).
		Scan(&v.ItemID, &probe, &v.ProbeSource, &probeMS, &v.ProbeError, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	if probe != "" {
		var p repoprobe.Proposal
		if json.Unmarshal([]byte(probe), &p) == nil {
			v.Probe = &p
		}
		at := time.UnixMilli(probeMS).UTC()
		v.ProbedAt = &at
	}
	_ = json.Unmarshal([]byte(notes), &v.Notes)
	if v.Notes == nil {
		v.Notes = []string{}
	}
	if v.Proposals, err = s.proposals(ctx, `WHERE p.item_id = ?`, v.ItemID); err != nil {
		return nil, err
	}
	// Oldest first: the order the setup proposes them in.
	sort.SliceStable(v.Proposals, func(i, j int) bool { return v.Proposals[i].CreatedAt.Before(v.Proposals[j].CreatedAt) })
	for _, p := range v.Proposals {
		if p.Target != TargetConfig {
			continue
		}
		if g := grantFields(strings.Split(p.Name, ",")); len(g) > 0 {
			v.Grants[p.ID] = g
		}
	}
	return v, nil
}

// ProposeSetup proposes a workspace's setup now (approver of the
// workspace): its pipeline from what the fleet offers and, when probe is
// given (sent from a person's checkout) or one is on record, its config
// from the repository. Open proposals of an earlier setup are replaced;
// decided ones stay.
func (s *Service) ProposeSetup(ctx context.Context, ws string, probe *repoprobe.Proposal, via string) (*SetupView, error) {
	ws = strings.TrimSpace(ws)
	if err := s.setupReady(); err != nil {
		return nil, err
	}
	if err := auth.RequireWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	source := ""
	if probe != nil {
		source = ProbeSent
	}
	if err := s.proposeSetup(ctx, ws, probe, source); err != nil {
		return nil, err
	}
	what := "pipeline"
	if probe != nil {
		what = "pipeline and config (from a repository probe sent with the request)"
	}
	s.record(ctx, audit.RecordInput{WorkspaceID: ws, EntityType: "workspace", EntityID: ws, Action: "watch.setup", Via: via,
		Notes: "setup proposed: " + what})
	return s.setupView(ctx, ws)
}

// proposeSetup records the setup proposals (internal). probe nil = the one
// on record, if any; source says where a new probe came from.
func (s *Service) proposeSetup(ctx context.Context, ws string, probe *repoprobe.Proposal, source string) error {
	now := s.now()
	in := internal(ctx)
	item, err := s.setupItem(in, ws)
	if err != nil {
		return err
	}
	probe = cleanProbe(ws, probe)
	if probe == nil {
		var raw string
		_ = s.db.QueryRowContext(in, `SELECT probe FROM watch_setups WHERE workspace_id = ?`, ws).Scan(&raw)
		if raw != "" {
			var p repoprobe.Proposal
			if json.Unmarshal([]byte(raw), &p) == nil {
				probe = &p
			}
		}
	} else {
		buf, err := json.Marshal(probe)
		if err != nil {
			return err
		}
		if _, err := s.db.ExecContext(in, `UPDATE watch_setups SET probe = ?, probe_source = ?, probe_ms = ?, probe_error = '', lease_worker = '', lease_key = '', lease_until_ms = 0, updated_ms = ? WHERE workspace_id = ?`,
			string(buf), source, now.UnixMilli(), now.UnixMilli(), ws); err != nil {
			return err
		}
	}
	var testing []string
	if probe != nil {
		testing = probe.Testing
	}
	setupIn, err := s.setup.SetupInputFor(in, ws, testing)
	if err != nil {
		return err
	}
	pipe := pipeline.ProposeSetup(setupIn)
	notes := append([]string{}, pipe.Notes...)
	var props []Proposal
	if probe != nil {
		props = append(props, configProposals(probe)...)
		notes = append(notes, probe.Notes...)
	} else {
		notes = append(notes, "No repository probe yet: the config (kits, setup, checks, push) is proposed once a worker with a clone reports one, or once one is sent from a checkout (skopos workspace config propose --send).")
	}
	for _, c := range pipe.Choices {
		buf, _ := json.Marshal(c.Settings)
		props = append(props, Proposal{Target: TargetPipeline, Name: c.Name, Change: pipelineChange(c), Why: c.Why, Value: buf})
	}
	snap, err := s.snapshot(ctx, ws)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(in, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// An earlier setup's open proposals give way to these.
	if _, err := tx.ExecContext(in, `DELETE FROM watch_proposals WHERE item_id = ? AND NOT EXISTS (SELECT 1 FROM watch_proposal_updates u WHERE u.proposal_id = watch_proposals.id)`, item); err != nil {
		return err
	}
	for i, p := range props {
		norm, names, err := parseValue(p.Target, p.Name, p.Value)
		if err != nil || norm == nil {
			slog.Warn("watch: a setup proposal's value was refused", "workspace", ws, "name", p.Name, "err", err)
			continue
		}
		base := pick(snap, p.Target, names)
		if _, err := tx.ExecContext(in, `
			INSERT INTO watch_proposals (id, workspace_id, item_id, run_id, target, name, change, why, evidence, same_as, created_ms, value, base)
			VALUES (?, ?, ?, '', ?, ?, ?, ?, '[]', '', ?, ?, ?)`,
			ids.New(), ws, item, p.Target, strings.Join(names, ","), p.Change, p.Why, now.UnixMilli()+int64(i), string(norm), string(base)); err != nil {
			return err
		}
	}
	nb, _ := json.Marshal(notes)
	if _, err := tx.ExecContext(in, `UPDATE watch_setups SET notes = ?, updated_ms = ? WHERE workspace_id = ?`, string(nb), now.UnixMilli(), ws); err != nil {
		return err
	}
	return tx.Commit()
}

// setupItem is the workspace's hidden setup item and its watch_setups row,
// made when there are none.
func (s *Service) setupItem(ctx context.Context, ws string) (string, error) {
	var item string
	err := s.db.QueryRowContext(ctx, `SELECT item_id FROM watch_setups WHERE workspace_id = ?`, ws).Scan(&item)
	if err == nil {
		return item, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	now := s.now().UTC()
	item = ids.New()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO inbox_items (id, workspace_id, title, content, status, author_agent_id, kind, created_at, updated_at)
		VALUES (?, ?, ?, '', 'done', 'setup', ?, ?, ?)`, item, ws, "Setup of "+ws, inbox.KindSetup, dbtime.Format(now), dbtime.Format(now)); err != nil {
		return "", err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO watch_setups (workspace_id, item_id, updated_ms) VALUES (?, ?, ?) ON CONFLICT (workspace_id) DO NOTHING`, ws, item, now.UnixMilli())
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Made at the same moment by another request: use that one.
		_ = tx.Rollback()
		err := s.db.QueryRowContext(ctx, `SELECT item_id FROM watch_setups WHERE workspace_id = ?`, ws).Scan(&item)
		return item, err
	}
	return item, tx.Commit()
}

// Bounds on what a probe brings along (it comes from a worker key or a
// person's checkout).
const (
	maxProbeNotes   = 20
	maxProbeWhy     = 8
	maxProbeLine    = 500
	maxProbeTesting = 10
)

// probeFields are the config fields a repository probe derives; anything
// else a probe carries is left out, since it comes from a worker key or a
// checkout and is offered for ticking.
var probeFields = map[string]bool{"kits": true, "setup": true, "checks": true, "push.kind": true, "push.pull_request": true, "push.remote_url": true}

// cleanProbe keeps of a probe what the repository probe itself writes:
// its fields (push only to the workspace's own address, as the probe
// derives it) and bounded text.
func cleanProbe(ws string, in *repoprobe.Proposal) *repoprobe.Proposal {
	if in == nil {
		return nil
	}
	out := &repoprobe.Proposal{Why: map[string][]string{}}
	fields := in.Config.Fields()
	keep := map[string]json.RawMessage{}
	for name, v := range fields {
		if probeFields[name] && !strings.HasPrefix(name, "push.") {
			keep[name] = v
		}
	}
	// The push block only as the probe writes it: the workspace's own
	// https address on github.com. Another address would send the push
	// token elsewhere.
	if p := in.Config.Push; p != nil && p.RemoteURL != nil && *p.RemoteURL == "https://"+ws+".git" && strings.HasPrefix(ws, "github.com/") {
		for name, v := range fields {
			if probeFields[name] && strings.HasPrefix(name, "push.") {
				keep[name] = v
			}
		}
	}
	if c, err := wsconfig.FromFields(keep); err == nil {
		out.Config = c
	}
	for name := range keep {
		for i, w := range in.Why[name] {
			if i >= maxProbeWhy {
				break
			}
			out.Why[name] = append(out.Why[name], oneLine(w, maxProbeLine))
		}
	}
	for i, n := range in.Notes {
		if i >= maxProbeNotes {
			break
		}
		out.Notes = append(out.Notes, oneLine(n, maxProbeLine))
	}
	for i, t := range in.Testing {
		if i >= maxProbeTesting {
			break
		}
		out.Testing = append(out.Testing, oneLine(t, maxProbeLine))
	}
	return out
}

// configProposals turns a repository probe into config proposals: the
// fields that run commands or widen what an agent may use (kits, setup,
// checks) together — they depend on each other, and each such proposal is
// applied on its own — and the rest (push) as another.
func configProposals(p *repoprobe.Proposal) []Proposal {
	fields := p.Config.Fields()
	var grant, plain []string
	for name := range fields {
		if len(grantFields([]string{name})) > 0 {
			grant = append(grant, name)
		} else {
			plain = append(plain, name)
		}
	}
	var out []Proposal
	for _, set := range [][]string{grant, plain} {
		if len(set) == 0 {
			continue
		}
		sort.Strings(set)
		f := map[string]json.RawMessage{}
		var why []string
		for _, n := range set {
			f[n] = fields[n]
			for _, w := range p.Why[n] {
				why = append(why, n+": "+w)
			}
		}
		c, err := wsconfig.FromFields(f)
		if err != nil {
			continue
		}
		buf, _ := json.Marshal(c)
		change := "Set " + strings.Join(set, ", ") + " from what the repository holds."
		out = append(out, Proposal{Target: TargetConfig, Name: strings.Join(set, ","), Change: change, Why: strings.Join(why, "\n"), Value: buf})
	}
	return out
}

func pipelineChange(c pipeline.SetupChoice) string {
	switch {
	case strings.HasPrefix(c.Name, "stages."):
		st := strings.TrimPrefix(c.Name, "stages.")
		return st + " runs on " + c.Settings.Stages[st].Members[0].Runner + "."
	case c.Name == "second_opinion_runner":
		return "A second opinion asked for without a runner goes to " + c.Settings.SecondOpinionRunner + "."
	case c.Name == "code_index":
		return "Idle workers keep the workspace's code index."
	}
	return c.Name
}

// SetupProbe is a probe handed to a worker: the workspace whose clone it
// is to read.
type SetupProbe struct {
	WorkspaceID string `json:"workspace_id"`
}

// setupProbeMax: probes handed out per claim.
const setupProbeMax = 3

// ClaimSetupProbes hands a worker the workspaces it names (those in its
// key's scope) that are not set up and have no repository probe yet,
// leased to it. Worker keys only.
func (s *Service) ClaimSetupProbes(ctx context.Context, workerID string, workspaces []string) ([]SetupProbe, error) {
	if !auth.MayHoldRunSecrets(ctx) {
		return nil, fmt.Errorf("%w: setup probes are for worker keys (skopos key edit <id> --worker)", auth.ErrOutOfScope)
	}
	if err := s.setupReady(); err != nil {
		return nil, err
	}
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return nil, fmt.Errorf("%w: a worker id is required", ErrInvalidInput)
	}
	p := auth.PrincipalFromContext(ctx)
	keyID := ""
	if p != nil {
		keyID = p.KeyID
	}
	now := s.now().UnixMilli()
	out := []SetupProbe{}
	for _, ws := range workspaces {
		if len(out) >= setupProbeMax {
			break
		}
		if ws = strings.TrimSpace(ws); ws == "" || !p.CanAccess(ws) {
			continue
		}
		setUp, _, err := s.setUp(ctx, ws)
		if err != nil || setUp {
			continue
		}
		if _, err := s.setupItem(internal(ctx), ws); err != nil {
			return nil, err
		}
		// A probe on record, a lease another worker holds, or a failure in
		// the last day: nothing to hand out.
		res, err := s.db.ExecContext(ctx, `
			UPDATE watch_setups SET lease_worker = ?, lease_key = ?, lease_until_ms = ?
			WHERE workspace_id = ? AND probe = '' AND (lease_until_ms < ? OR (lease_worker = ? AND lease_key = ?))
			  AND (probe_error = '' OR updated_ms < ?)`,
			workerID, keyID, now+setupLease.Milliseconds(), ws, now, workerID, keyID, now-(24*time.Hour).Milliseconds())
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			out = append(out, SetupProbe{WorkspaceID: ws})
		}
	}
	return out, nil
}

// ErrProbeNotHeld: a probe reported by a worker that does not hold it.
var ErrProbeNotHeld = errors.New("this worker does not hold the probe")

// ReportSetupProbe takes a worker's probe of a workspace it holds and
// proposes the setup from it; errText = the probe failed (asked again in a
// day).
func (s *Service) ReportSetupProbe(ctx context.Context, workerID, ws string, probe *repoprobe.Proposal, errText string) error {
	if !auth.MayHoldRunSecrets(ctx) {
		return fmt.Errorf("%w: setup probes are for worker keys", auth.ErrOutOfScope)
	}
	if err := s.setupReady(); err != nil {
		return err
	}
	ws = strings.TrimSpace(ws)
	if err := auth.RequireWorkspaceQuiet(ctx, ws); err != nil {
		return fmt.Errorf("%w: workspace %s", ErrNotFound, ws)
	}
	keyID := ""
	if p := auth.PrincipalFromContext(ctx); p != nil {
		keyID = p.KeyID
	}
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM watch_setups WHERE workspace_id = ? AND lease_worker = ? AND lease_key = ? AND lease_until_ms >= ?`,
		ws, strings.TrimSpace(workerID), keyID, s.now().UnixMilli()).Scan(&n)
	if n == 0 {
		return ErrProbeNotHeld
	}
	if probe == nil {
		_, err := s.db.ExecContext(ctx, `UPDATE watch_setups SET probe_error = ?, lease_worker = '', lease_key = '', lease_until_ms = 0, updated_ms = ? WHERE workspace_id = ?`,
			clip(cmpOr(errText, "the probe failed"), maxNote), s.now().UnixMilli(), ws)
		return err
	}
	if err := s.proposeSetup(ctx, ws, probe, ProbeWorker); err != nil {
		return err
	}
	s.record(internal(ctx), audit.RecordInput{WorkspaceID: ws, EntityType: "workspace", EntityID: ws, Action: "watch.setup",
		Via: audit.ViaWorker, Notes: "setup proposed from worker " + strings.TrimSpace(workerID) + "'s repository probe"})
	return nil
}

func cmpOr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
