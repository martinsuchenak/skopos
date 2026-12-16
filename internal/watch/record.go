package watch

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/runs"
	"github.com/martinsuchenak/skopos/internal/textcut"
	"github.com/martinsuchenak/skopos/internal/wsconfig"
)

// Recorder stores a watch run's result in the report's transaction
// (runs.WatchRecorder). It never fails a report over what the agent wrote:
// a result it cannot read is kept as one observation saying so, and a
// proposal that fails the check is kept as an observation.
type Recorder struct{}

// RecordWatch implements runs.WatchRecorder.
func (Recorder) RecordWatch(ctx context.Context, tx *sql.Tx, run *runs.Run, raw json.RawMessage, now time.Time) error {
	var res Result
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &res); err != nil {
			res = Result{Observations: []Observation{{Kind: "other", Text: "The watch's result could not be read: " + err.Error()}}}
		}
	}
	obs, props := check(ctx, tx, run.WorkspaceID, res)
	ms := now.UnixMilli()
	for _, o := range obs {
		ev, _ := json.Marshal(o.Evidence)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO watch_observations (id, workspace_id, item_id, run_id, kind, text, evidence, created_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			ids.New(), run.WorkspaceID, run.ItemID, run.ID, o.Kind, o.Text, string(ev), ms); err != nil {
			return fmt.Errorf("recording a watch observation: %w", err)
		}
	}
	for _, p := range props {
		ev, _ := json.Marshal(p.Evidence)
		value, base := "", ""
		if len(p.Value) > 0 {
			value = string(p.Value)
			_, names, _ := parseValue(p.Target, p.Name, p.Value)
			if b := baseFor(ctx, tx, run.ID, p.Target, names); len(b) > 0 {
				base = string(b)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO watch_proposals (id, workspace_id, item_id, run_id, target, name, change, why, evidence, same_as, created_ms, value, base)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ids.New(), run.WorkspaceID, run.ItemID, run.ID, p.Target, p.Name, p.Change, p.Why, string(ev), p.SameAs, ms, value, base); err != nil {
			return fmt.Errorf("recording a watch proposal: %w", err)
		}
	}
	return nil
}

// check bounds and validates a result: observations and proposals as they
// will be stored. A proposal that fails becomes an observation of kind
// "proposal" with the reason.
func check(ctx context.Context, q queryer, ws string, res Result) ([]Observation, []Proposal) {
	var obs []Observation
	var props []Proposal
	for _, o := range res.Observations {
		text := clip(o.Text, maxText)
		if text == "" {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(o.Kind))
		if !observationKinds[kind] || kind == "proposal" {
			kind = "other"
		}
		obs = append(obs, Observation{Kind: kind, Text: text, Evidence: evidence(o.Evidence)})
	}
	for _, p := range res.Proposals {
		p.Target = strings.ToLower(strings.TrimSpace(p.Target))
		p.Name = strings.TrimSpace(p.Name)
		p.Change = clip(p.Change, maxChange)
		p.Why = clip(p.Why, maxText)
		p.Evidence = evidence(p.Evidence)
		p.Base = nil // the server's, from what the run read
		p.Value = unquote(p.Value)
		var dropped string
		if p.Target == TargetRepository {
			p.Value = nil
		} else if v, names, err := parseValue(p.Target, p.Name, p.Value); err != nil {
			// The proposal stays, as text: the person makes the change.
			p.Value, dropped = nil, err.Error()
		} else if v != nil {
			p.Value = v
			if p.Target != TargetBrief {
				p.Name = strings.Join(names, ",") // what the value sets
			}
		}
		if why := proposalProblem(p); why != "" {
			text := fmt.Sprintf("A proposal was not kept (%s): %s %s: %s", why, p.Target, oneLine(p.Name, maxName), clip(p.Change, 1000))
			obs = append(obs, Observation{Kind: "proposal", Text: text, Evidence: p.Evidence})
			continue
		}
		p.SameAs = strings.TrimSpace(p.SameAs)
		if p.SameAs != "" && !proposalIn(ctx, q, ws, p.SameAs) {
			p.SameAs = "" // only an earlier proposal of this workspace
		}
		if dropped != "" {
			obs = append(obs, Observation{Kind: "proposal", Evidence: p.Evidence,
				Text: fmt.Sprintf("The value of the proposal %s %s was left out (%s): accepting it only marks it.", p.Target, oneLine(p.Name, maxName), clip(dropped, 1000))})
		}
		props = append(props, p)
	}
	if n := len(obs) - maxObservations; n > 0 {
		obs = append(obs[:maxObservations-1], Observation{Kind: "other", Text: fmt.Sprintf("%d more observations were left out (at most %d are kept).", n+1, maxObservations)})
	}
	if n := len(props) - maxProposals; n > 0 {
		props = props[:maxProposals]
		obs = append(obs, Observation{Kind: "other", Text: fmt.Sprintf("%d more proposals were left out (at most %d are kept).", n, maxProposals)})
	}
	return obs, props
}

// proposalProblem is why a proposal cannot be kept ("" = it can).
func proposalProblem(p Proposal) string {
	switch {
	case p.Name == "" || p.Change == "":
		return "no name or no change"
	case len(p.Name) > maxName || strings.ContainsAny(p.Name, "\r\n"):
		return "the name is not one short line"
	}
	switch p.Target {
	case TargetRepository, TargetBrief:
	case TargetConfig:
		for _, f := range strings.Split(p.Name, ",") {
			if !configField(strings.TrimSpace(f)) {
				return "no config field is named " + f
			}
		}
	case TargetPipeline:
		// What is optimised does not judge itself: the watcher's own
		// settings are not its to propose.
		if strings.HasPrefix(strings.ToLower(p.Name), "watch") {
			return "the watcher's own settings"
		}
	default:
		return "an unknown target"
	}
	return ""
}

// configField reports whether name is a workspace config field
// (wsconfig's flattened names: "setup", "push.kind", "stages.review").
func configField(name string) bool {
	if strings.HasPrefix(name, "push.") || strings.HasPrefix(name, "stages.") {
		return len(name) > len("push.")
	}
	_, ok := wsconfig.Defaults().Fields()[name]
	if !ok {
		switch name {
		case "push", "clone_url", "mcp", "mcp_servers", "kits", "stages":
			return true
		}
	}
	return ok
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func proposalIn(ctx context.Context, q queryer, ws, id string) bool {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM watch_proposals WHERE id = ? AND workspace_id = ?`, id, ws).Scan(&n)
	return err == nil && n > 0
}

func evidence(in []string) []string {
	out := []string{}
	for _, e := range in {
		e = oneLine(e, maxEvidenceLen)
		if e != "" && len(out) < maxEvidence {
			out = append(out, e)
		}
	}
	return out
}

func clip(s string, max int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, "�"))
	if len(s) > max {
		return textcut.Truncate(s, max) + "…"
	}
	return s
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	return clip(s, max)
}

// unquote reads a value the agent wrote as a JSON string (its schema asks
// for one: a runner without native structured output checks objects with
// string fields only) as the document it holds.
func unquote(raw json.RawMessage) json.RawMessage {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || raw[0] != '"' {
		return raw
	}
	var inner string
	if json.Unmarshal(raw, &inner) != nil {
		return raw
	}
	return json.RawMessage(strings.TrimSpace(inner))
}
