package watch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/wsconfig"
)

// A proposal for a brief, a config field or the pipeline may carry a value:
// what accepting it applies, through the service that holds the setting and
// as the person who accepts it — their permission, the save's checks, its
// audit entry. Without a value, accepting only marks the proposal.

// ConfigStore is the workspace config service (internal/wsconfig).
type ConfigStore interface {
	Get(ctx context.Context, kind, id string) (*wsconfig.View, error)
	Check(ctx context.Context, kind, id string, raw []byte) (*wsconfig.CheckResult, error)
	SetIf(ctx context.Context, kind, id string, c wsconfig.Config, via, note, ifRev string) (*wsconfig.View, error)
}

// PipelineStore is the pipeline service: settings and briefs.
type PipelineStore interface {
	Get(ctx context.Context, kind, id string) (*pipeline.View, error)
	PlanPut(ctx context.Context, kind, id string, in pipeline.Settings) (string, error)
	Put(ctx context.Context, kind, id string, in pipeline.Settings, via string) (*pipeline.View, error)
	Briefs(ctx context.Context, kind, id string) ([]pipeline.Brief, error)
	Brief(ctx context.Context, kind, id, name string) (*pipeline.BriefView, error)
	SetBrief(ctx context.Context, kind, id, name, body, via string) (*pipeline.Brief, error)
}

// SetStores wires the services a proposal's value is applied through.
func (s *Service) SetStores(c ConfigStore, p PipelineStore) { s.configs, s.pipes = c, p }

// Bounds on what a snapshot carries for the watcher.
const (
	maxSnapshotBriefs    = 20
	maxSnapshotBriefText = 32 << 10
)

// Snapshot is what applies to a workspace's settings at one moment: what
// the watcher reads before it proposes, and what a proposal's value is
// compared with.
type Snapshot struct {
	// Managed: the workspace has a config of its own (wsconfig).
	Managed bool `json:"managed"`
	// Config: every field's value in force (a field nothing sets has its
	// default), and where each set one comes from.
	Config        *wsconfig.Config  `json:"config,omitempty"`
	ConfigSources map[string]string `json:"config_sources,omitempty"`
	// Pipeline: the routing in force (stages, agents default, second
	// opinion runner, needs stages, code index).
	Pipeline        pipeline.Settings `json:"pipeline"`
	PipelineSources map[string]string `json:"pipeline_sources,omitempty"`
	Briefs          []SnapshotBrief   `json:"briefs"`
}

// SnapshotBrief is a brief in force and where it comes from.
type SnapshotBrief struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	// Text may be cut (maxSnapshotBriefText over all briefs); SHA256 is
	// of the whole text, so a change past the cut still shows.
	Text   string `json:"text"`
	SHA256 string `json:"sha256"`
}

// briefState is a brief as a preview compares it: its text and the hash
// of its whole text.
type briefState struct {
	Text   string `json:"text"`
	SHA256 string `json:"sha256,omitempty"`
}

func textHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// snapshot reads what applies to ws now, as the server (internal): the
// callers check the reader first.
func (s *Service) snapshot(ctx context.Context, ws string) (*Snapshot, error) {
	ctx = internal(ctx)
	snap := &Snapshot{Briefs: []SnapshotBrief{}, Pipeline: pipeline.Settings{Stages: map[string]pipeline.StageSetting{}}}
	if s.configs != nil {
		v, err := s.configs.Get(ctx, wsconfig.KindWorkspace, ws)
		if err != nil {
			return nil, fmt.Errorf("reading the workspace config: %w", err)
		}
		if v.Effective != nil {
			c := wsconfig.Complete(v.Effective.Config)
			snap.Managed, snap.Config, snap.ConfigSources = v.Effective.Managed, &c, v.Effective.Sources
		}
	}
	if s.pipes != nil {
		v, err := s.pipes.Get(ctx, pipeline.KindWorkspace, ws)
		if err != nil {
			return nil, fmt.Errorf("reading the pipeline settings: %w", err)
		}
		src := map[string]string{}
		for stage, e := range v.Effective {
			snap.Pipeline.Stages[stage] = e.StageSetting
			src["stages."+stage] = e.Source
		}
		snap.Pipeline.AgentsDefault, src["agents_default"] = v.EffectiveAgentsDefault, v.AgentsDefaultSource
		snap.Pipeline.SecondOpinionRunner, src["second_opinion_runner"] = v.EffectiveSecondOpinionRunner, v.SecondOpinionSource
		snap.Pipeline.NeedsStages, src["needs_stages"] = v.EffectiveNeedsStages, v.NeedsStagesSource
		snap.Pipeline.CodeIndex = v.Own.CodeIndex
		for k, v := range src {
			if v == "" {
				delete(src, k)
			}
		}
		snap.PipelineSources = src
		briefs, err := s.pipes.Briefs(ctx, pipeline.KindWorkspace, ws)
		if err != nil {
			return nil, fmt.Errorf("reading the briefs: %w", err)
		}
		left := maxSnapshotBriefText
		for _, b := range briefs {
			if len(snap.Briefs) >= maxSnapshotBriefs {
				break
			}
			full, err := s.pipes.Brief(ctx, pipeline.KindWorkspace, ws, b.Name)
			if err != nil {
				continue
			}
			text, whole := full.Body, textHash(full.Body)
			if len(text) > left {
				text = clip(text, max(left, 0))
			}
			left -= len(text)
			snap.Briefs = append(snap.Briefs, SnapshotBrief{Name: b.Name, Source: b.Source, Text: text, SHA256: whole})
		}
	}
	return snap, nil
}

// briefValue is a brief proposal's value: the brief's whole new text.
type briefValue struct {
	Text string `json:"text"`
}

// parseValue checks a value for its target as a save checks each field,
// and returns it in its one form with the setting names it sets. A brief's
// name is the proposal's.
func parseValue(target, name string, raw json.RawMessage) (json.RawMessage, []string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil, nil
	}
	switch target {
	case TargetConfig:
		if probs := wsconfig.FieldProblems(raw); len(probs) > 0 {
			parts := make([]string, 0, len(probs))
			for _, p := range probs {
				parts = append(parts, strings.TrimSpace(p.Field+" "+p.Message))
			}
			return nil, nil, errors.New(strings.Join(parts, "; "))
		}
		var c wsconfig.Config
		if err := strictJSON(raw, &c); err != nil {
			return nil, nil, err
		}
		if c.Empty() {
			return nil, nil, errors.New("it sets no field")
		}
		out, _ := json.Marshal(c)
		return out, c.FieldNames(), nil
	case TargetPipeline:
		var in pipeline.Settings
		if err := strictJSON(raw, &in); err != nil {
			return nil, nil, err
		}
		if in.Watch != nil {
			return nil, nil, errors.New("the watcher's own settings")
		}
		norm, err := pipeline.Normalize(in)
		if err != nil {
			return nil, nil, errors.New(strings.TrimPrefix(err.Error(), pipeline.ErrInvalidInput.Error()+": "))
		}
		names := pipelineSet(norm)
		if len(names) == 0 {
			return nil, nil, errors.New("it sets nothing")
		}
		out, _ := json.Marshal(norm)
		return out, names, nil
	case TargetBrief:
		var b briefValue
		if err := strictJSON(raw, &b); err != nil {
			return nil, nil, err
		}
		_, body, err := pipeline.NormalizeBrief(name, b.Text)
		if err != nil {
			return nil, nil, errors.New(strings.TrimPrefix(err.Error(), pipeline.ErrInvalidInput.Error()+": "))
		}
		out, _ := json.Marshal(briefValue{Text: body})
		return out, []string{name}, nil
	}
	return nil, nil, errors.New("a " + target + " proposal takes no value")
}

func strictJSON(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

// pipelineSet names what a partial pipeline document sets, sorted.
func pipelineSet(st pipeline.Settings) []string {
	var out []string
	for stage := range st.Stages {
		out = append(out, "stages."+stage)
	}
	if st.AgentsDefault != "" {
		out = append(out, "agents_default")
	}
	if st.SecondOpinionRunner != "" {
		out = append(out, "second_opinion_runner")
	}
	if len(st.NeedsStages) > 0 {
		out = append(out, "needs_stages")
	}
	if st.CodeIndex != nil {
		out = append(out, "code_index")
	}
	sort.Strings(out)
	return out
}

// pick takes the named settings out of a snapshot, in the value's shape:
// what applies now to what a value would set.
func pick(snap *Snapshot, target string, names []string) json.RawMessage {
	if snap == nil {
		return nil
	}
	switch target {
	case TargetConfig:
		if snap.Config == nil {
			return nil
		}
		all := snap.Config.Fields()
		f := map[string]json.RawMessage{}
		for _, n := range names {
			if v, ok := all[n]; ok {
				f[n] = v
			}
		}
		c, err := wsconfig.FromFields(f)
		if err != nil {
			return nil
		}
		out, _ := json.Marshal(c)
		return out
	case TargetPipeline:
		out := pipeline.Settings{Stages: map[string]pipeline.StageSetting{}}
		for _, n := range names {
			switch n {
			case "agents_default":
				out.AgentsDefault = snap.Pipeline.AgentsDefault
			case "second_opinion_runner":
				out.SecondOpinionRunner = snap.Pipeline.SecondOpinionRunner
			case "needs_stages":
				out.NeedsStages = snap.Pipeline.NeedsStages
			case "code_index":
				out.CodeIndex = snap.Pipeline.CodeIndex
			default:
				if stage, ok := strings.CutPrefix(n, "stages."); ok {
					if st, ok := snap.Pipeline.Stages[stage]; ok {
						out.Stages[stage] = st
					}
				}
			}
		}
		buf, _ := json.Marshal(out)
		return buf
	case TargetBrief:
		var st briefState
		for _, b := range snap.Briefs {
			if len(names) > 0 && b.Name == names[0] {
				st = briefState{Text: b.Text, SHA256: b.SHA256}
			}
		}
		buf, _ := json.Marshal(st)
		return buf
	}
	return nil
}

// briefNow is a brief in force for ws, read in full (internal): its state
// and where it comes from ("" = none is held).
func (s *Service) briefNow(ctx context.Context, ws, name string) (briefState, string, error) {
	b, err := s.pipes.Brief(internal(ctx), pipeline.KindWorkspace, ws, name)
	if errors.Is(err, pipeline.ErrNotFound) {
		return briefState{SHA256: textHash("")}, "", nil
	}
	if err != nil {
		return briefState{}, "", err
	}
	return briefState{Text: b.Body, SHA256: textHash(b.Body)}, b.Source, nil
}

// overlayPipeline lays a partial document over an owner's own settings: a
// stage it names replaces the owner's; a setting it sets replaces it.
func overlayPipeline(own, over pipeline.Settings) pipeline.Settings {
	out := own
	out.Stages = map[string]pipeline.StageSetting{}
	for k, v := range own.Stages {
		out.Stages[k] = v
	}
	for k, v := range over.Stages {
		out.Stages[k] = v
	}
	if over.AgentsDefault != "" {
		out.AgentsDefault = over.AgentsDefault
	}
	if over.SecondOpinionRunner != "" {
		out.SecondOpinionRunner = over.SecondOpinionRunner
	}
	if len(over.NeedsStages) > 0 {
		out.NeedsStages = over.NeedsStages
	}
	if over.CodeIndex != nil {
		out.CodeIndex = over.CodeIndex
	}
	return out
}

// grantFields: config fields whose value runs code on a worker or widens
// what an agent may do. A value setting one is shown as such, and the
// setup dialog never ticks it for the person.
func grantFields(names []string) []string {
	var out []string
	for _, n := range names {
		if wsconfig.IsCommandField(n) || n == "mcp" || n == "mcp_servers" {
			out = append(out, n)
		}
	}
	return out
}

// Preview is what accepting a proposal with its value would do, written
// before anything is: the person reads it, then accepts.
type Preview struct {
	ProposalID string `json:"proposal_id"`
	Target     string `json:"target"`
	Name       string `json:"name"`
	// Sets: the settings the value sets.
	Sets []string `json:"sets"`
	// Value: what would be applied; Current: what applies to the same
	// settings now; Base: what applied when the watcher proposed it.
	Value   json.RawMessage `json:"value"`
	Current json.RawMessage `json:"current,omitempty"`
	Base    json.RawMessage `json:"base,omitempty"`
	// Sources: where each current setting comes from ("workspace",
	// "group:<name>"; none = its default).
	Sources map[string]string `json:"sources,omitempty"`
	// Stale: the settings changed since the watcher read them.
	Stale bool `json:"stale"`
	// Grants: config fields that run code on a worker or widen what an
	// agent may do.
	Grants []string `json:"grants,omitempty"`
	// MakesManaged: the workspace has no config of its own; this save
	// gives it one, and its workers' files stop applying to it.
	MakesManaged bool `json:"makes_managed,omitempty"`
	// Changed: what the save would change (none = it is in force already).
	Changed []string `json:"changed"`
	// Problems: why the save would be refused.
	Problems []string `json:"problems"`
	// CanApply: the caller may make this save; CannotApply says why not.
	CanApply    bool   `json:"can_apply"`
	CannotApply string `json:"cannot_apply,omitempty"`
	// Current's fingerprint: passed back with the accept, which is refused
	// when the settings changed in between.
	Token string `json:"token"`

	// For the apply: the owner's document after the change.
	nextConfig   *wsconfig.Config
	configRev    string
	nextPipeline *pipeline.Settings
	pipelineWas  []byte
	briefText    string
}

func fingerprint(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// isSetup reports a proposal of a workspace's first setup (its item is the
// hidden setup item): only those may make a workspace managed.
func (s *Service) isSetup(ctx context.Context, p *Proposal) bool {
	var kind string
	_ = s.db.QueryRowContext(ctx, `SELECT kind FROM inbox_items WHERE id = ?`, p.ItemID).Scan(&kind)
	return kind == inbox.KindSetup
}

// PreviewApply says what accepting the proposal would apply (approver of
// its workspace). value overrides the proposal's (the person's edit; nil =
// the proposal's own).
func (s *Service) PreviewApply(ctx context.Context, id string, value json.RawMessage) (*Preview, error) {
	p, err := s.proposal(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	return s.preview(ctx, p, value)
}

func (s *Service) preview(ctx context.Context, p *Proposal, value json.RawMessage) (*Preview, error) {
	if len(bytes.TrimSpace(value)) == 0 {
		value = p.Value
	}
	if len(value) == 0 {
		return nil, fmt.Errorf("%w: the proposal has no value to apply: accept it and make the change yourself", ErrInvalidInput)
	}
	norm, names, err := parseValue(p.Target, p.Name, value)
	if err != nil {
		return nil, fmt.Errorf("%w: the value: %s", ErrInvalidInput, err.Error())
	}
	if s.configs == nil || s.pipes == nil {
		return nil, fmt.Errorf("%w: applying is not available on this server", ErrInvalidInput)
	}
	snap, err := s.snapshot(ctx, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	cur := pick(snap, p.Target, names)
	var brief briefState
	briefSource := ""
	if p.Target == TargetBrief {
		// The snapshot cuts long briefs: the preview reads this one whole.
		if brief, briefSource, err = s.briefNow(ctx, p.WorkspaceID, p.Name); err != nil {
			return nil, err
		}
		cur, _ = json.Marshal(brief)
	}
	pv := &Preview{ProposalID: p.ID, Target: p.Target, Name: p.Name, Sets: names, Value: norm, Current: cur,
		Base: p.Base, Changed: []string{}, Problems: []string{}, Token: fingerprint(cur), Sources: map[string]string{}}
	switch {
	case len(p.Base) == 0:
	case p.Target == TargetBrief:
		var base briefState
		_ = json.Unmarshal(p.Base, &base)
		if base.SHA256 != "" {
			pv.Stale = base.SHA256 != brief.SHA256
		} else {
			pv.Stale = base.Text != brief.Text
		}
	default:
		pv.Stale = !bytes.Equal(pick(baseSnapshot(p.Target, p.Base, names), p.Target, names), cur)
	}
	switch p.Target {
	case TargetConfig:
		for _, n := range names {
			if src := snap.ConfigSources[n]; src != "" {
				pv.Sources[n] = src
			}
		}
		pv.Grants = grantFields(names)
		v, err := s.configs.Get(ctx, wsconfig.KindWorkspace, p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		own := wsconfig.Config{}
		if v.Config != nil {
			own = *v.Config
		} else {
			pv.MakesManaged = true
		}
		var over wsconfig.Config
		_ = json.Unmarshal(norm, &over)
		next := wsconfig.Overlay(own, over)
		pv.nextConfig, pv.configRev = &next, v.Rev
		raw, _ := json.Marshal(next)
		res, err := s.configs.Check(ctx, wsconfig.KindWorkspace, p.WorkspaceID, raw)
		if err != nil {
			pv.CannotApply = forPerson(err)
		} else {
			pv.Changed = res.Changed
			for _, pr := range res.Problems {
				pv.Problems = append(pv.Problems, strings.TrimSpace(pr.Field+" "+pr.Message))
			}
		}
		if pv.MakesManaged && !s.isSetup(ctx, p) && pv.CannotApply == "" {
			pv.CannotApply = "the workspace has no config of its own: applying would make it managed, and its workers' files would stop applying to it. Set the workspace up first (the Set up dialog, or skopos workspace config import), then apply this."
		}
	case TargetPipeline:
		for _, n := range names {
			if src := snap.PipelineSources[n]; src != "" {
				pv.Sources[n] = src
			}
		}
		v, err := s.pipes.Get(ctx, pipeline.KindWorkspace, p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		var over pipeline.Settings
		_ = json.Unmarshal(norm, &over)
		next := overlayPipeline(v.Own, over)
		pv.nextPipeline = &next
		pv.pipelineWas, _ = json.Marshal(v.Own)
		changes, err := s.pipes.PlanPut(ctx, pipeline.KindWorkspace, p.WorkspaceID, next)
		switch {
		case err == nil:
			if changes != "" {
				pv.Changed = names
			}
		case permissionError(err):
			pv.CannotApply = forPerson(err)
		default:
			pv.Problems = append(pv.Problems, forPerson(err))
		}
	case TargetBrief:
		if briefSource != "" {
			pv.Sources[p.Name] = briefSource
		}
		var b briefValue
		_ = json.Unmarshal(norm, &b)
		pv.briefText = b.Text
		if b.Text != brief.Text || briefSource != pipeline.KindWorkspace {
			pv.Changed = names
		}
		if err := auth.RequireWorkspace(ctx, p.WorkspaceID); err != nil {
			pv.CannotApply = forPerson(err)
		}
	}
	if pv.CannotApply == "" {
		pv.CanApply = true
	}
	return pv, nil
}

// baseSnapshot turns a stored base (a value-shaped document) back into a
// snapshot pick reads, so base and current compare in one form.
func baseSnapshot(target string, base json.RawMessage, names []string) *Snapshot {
	snap := &Snapshot{Pipeline: pipeline.Settings{Stages: map[string]pipeline.StageSetting{}}}
	switch target {
	case TargetConfig:
		var c wsconfig.Config
		if json.Unmarshal(base, &c) != nil {
			return nil
		}
		snap.Config = &c
	case TargetPipeline:
		if json.Unmarshal(base, &snap.Pipeline) != nil {
			return nil
		}
		if snap.Pipeline.Stages == nil {
			snap.Pipeline.Stages = map[string]pipeline.StageSetting{}
		}
	case TargetBrief:
		var b briefState
		if json.Unmarshal(base, &b) != nil || len(names) == 0 {
			return nil
		}
		snap.Briefs = []SnapshotBrief{{Name: names[0], Text: b.Text, SHA256: b.SHA256}}
	}
	return snap
}

func permissionError(err error) bool {
	return errors.Is(err, auth.ErrApproverRequired) || errors.Is(err, auth.ErrOutOfScope) ||
		errors.Is(err, auth.ErrRootRequired) || errors.Is(err, auth.ErrAdminRequired)
}

// forPerson is an error's text without the sentinel in front.
func forPerson(err error) string {
	msg := err.Error()
	for _, s := range []error{wsconfig.ErrInvalid, wsconfig.ErrConflict, pipeline.ErrInvalidInput, pipeline.ErrConflict} {
		msg = strings.TrimPrefix(msg, s.Error()+": ")
	}
	return msg
}

// ApplyInput is what an accept may say about the value.
type ApplyInput struct {
	// Apply: false = only mark the proposal (the person makes the change);
	// nil = apply when the proposal has a value.
	Apply *bool
	// Value: the person's edit of the value (nil = the proposal's).
	Value json.RawMessage
	// Token: the preview's; refused when the settings changed since.
	Token string
}

// apply makes the change a preview showed, as the caller, and returns what
// it became ("config:<rev>", "brief:<rev>", "pipeline").
func (s *Service) apply(ctx context.Context, p *Proposal, pv *Preview, via string) (string, error) {
	note := "watcher proposal " + p.ID
	switch p.Target {
	case TargetConfig:
		v, err := s.configs.SetIf(ctx, wsconfig.KindWorkspace, p.WorkspaceID, *pv.nextConfig, via, note, pv.configRev)
		if err != nil {
			return "", err
		}
		return "config:" + v.Rev, nil
	case TargetPipeline:
		// A pipeline save replaces the whole document and carries no
		// revision: a save that landed since the preview read it must not
		// be overwritten.
		v, err := s.pipes.Get(internal(ctx), pipeline.KindWorkspace, p.WorkspaceID)
		if err != nil {
			return "", err
		}
		if now, _ := json.Marshal(v.Own); !bytes.Equal(now, pv.pipelineWas) {
			return "", fmt.Errorf("%w: the pipeline settings were saved by someone else meanwhile; look again", ErrConflict)
		}
		if _, err := s.pipes.Put(ctx, pipeline.KindWorkspace, p.WorkspaceID, *pv.nextPipeline, via); err != nil {
			return "", err
		}
		return "pipeline", nil
	case TargetBrief:
		b, err := s.pipes.SetBrief(ctx, pipeline.KindWorkspace, p.WorkspaceID, p.Name, pv.briefText, via)
		if err != nil {
			return "", err
		}
		return "brief:" + b.Rev, nil
	}
	return "", fmt.Errorf("%w: a %s proposal is not applied", ErrInvalidInput, p.Target)
}

// prepareApply decides whether an accept applies the value, and checks it
// before the decision is claimed: a refused value leaves the proposal open.
func (s *Service) prepareApply(ctx context.Context, p *Proposal, in ApplyInput) (*Preview, error) {
	if p.Target == TargetRepository {
		return nil, nil
	}
	want := len(p.Value) > 0 || len(bytes.TrimSpace(in.Value)) > 0
	if in.Apply != nil {
		if *in.Apply && !want {
			return nil, fmt.Errorf("%w: the proposal has no value to apply: accept it and make the change yourself", ErrInvalidInput)
		}
		want = *in.Apply
	}
	if !want {
		return nil, nil
	}
	pv, err := s.preview(ctx, p, in.Value)
	if err != nil {
		return nil, err
	}
	switch {
	case !pv.CanApply:
		return nil, fmt.Errorf("%w: %s (accept without applying to only mark it)", ErrCannotApply, pv.CannotApply)
	case len(pv.Problems) > 0:
		return nil, fmt.Errorf("%w: the change would be refused: %s", ErrInvalidInput, strings.Join(pv.Problems, "; "))
	case in.Token != "" && in.Token != pv.Token:
		return nil, fmt.Errorf("%w: the settings changed since you looked; look again", ErrConflict)
	}
	return pv, nil
}

// ErrCannotApply: the caller may accept the proposal but not make the
// change it applies.
var ErrCannotApply = errors.New("cannot apply")

// seen records what a watch run read of its workspace's settings.
func (s *Service) seen(ctx context.Context, runID, itemID string, snap *Snapshot) {
	buf, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO watch_seen (run_id, item_id, snapshot, created_ms) VALUES (?, ?, ?, ?)
		ON CONFLICT(run_id) DO UPDATE SET snapshot = excluded.snapshot, created_ms = excluded.created_ms`,
		runID, itemID, string(buf), s.now().UnixMilli()); err != nil {
		slog.Warn("watch: recording what the watch read of the settings", "run", runID, "err", err)
	}
}

// baseFor is what applied to a value's settings when the run read them
// ("" = the run did not read the settings).
func baseFor(ctx context.Context, q queryer, runID, target string, names []string) json.RawMessage {
	var raw string
	if err := q.QueryRowContext(ctx, `SELECT snapshot FROM watch_seen WHERE run_id = ?`, runID).Scan(&raw); err != nil {
		return nil
	}
	var snap Snapshot
	if json.Unmarshal([]byte(raw), &snap) != nil {
		return nil
	}
	if snap.Pipeline.Stages == nil {
		snap.Pipeline.Stages = map[string]pipeline.StageSetting{}
	}
	return pick(&snap, target, names)
}
